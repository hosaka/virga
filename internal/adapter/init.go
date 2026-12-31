package adapter

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"hosaka.cc/virga/topology"
)

var (
	// ErrExists means there is a virga directory already.
	ErrExists = errors.New("exists already")

	// ErrName means a topology can't have the name given.
	ErrName = errors.New("isn't a name for a topology. Use lower-case letters, digits and hyphens, and a letter or a digit first")

	// ErrNotCheckout means a directory isn't a checkout of Virga.
	ErrNotCheckout = errors.New("isn't the source code of " + Own)
)

var topologyName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

//go:embed template
var templates embed.FS

// InitOptions is what Init creates a virga directory from.
type InitOptions struct {
	In      string // the directory virga/ is created in
	Name    string // the topology's name
	Version string // the Virga version to require, "" with Replace
	Replace string // a Virga checkout to replace it with, "" for none
	Stderr  io.Writer

	Topology []byte   // the content of topology.yaml, nil for the reference topology under Name
	Modules  []string // Virga's modules that main.go loads beside incusos and cluster
}

// dir is the virga directory that Init creates.
func (o InitOptions) dir() string {
	return filepath.Join(o.In, "virga")
}

// Check is why Init refuses o, before it creates anything.
func Check(o InitOptions) error {
	if !topologyName.MatchString(o.Name) {
		return fmt.Errorf("%q %w", o.Name, ErrName)
	}

	if o.Replace != "" {
		_, err := checkoutPath(o.Replace)
		if err != nil {
			return err
		}
	}

	_, err := exec.LookPath("go")
	if err != nil {
		return ErrNoGo
	}

	_, err = os.Lstat(o.dir())

	switch {
	case err == nil:
		return fmt.Errorf("%s %w", o.dir(), ErrExists)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

// Init creates In/virga with one passing scenario, tidies its go.mod and has git ignore install images in In. When it fails it leaves no directory it made.
func Init(ctx context.Context, o InitOptions) (err error) {
	err = Check(o)
	if err != nil {
		return err
	}

	files, err := o.files()
	if err != nil {
		return err
	}

	dir := o.dir()

	err = os.Mkdir(dir, 0o755)
	if err != nil {
		return err
	}

	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()

	for name, content := range files {
		err = os.WriteFile(filepath.Join(dir, name), content, 0o644)
		if err != nil {
			return err
		}
	}

	cmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = o.Stderr, o.Stderr

	err = cmd.Run()
	if err != nil {
		return fmt.Errorf("go mod tidy: %w", err)
	}

	return ignoreImages(o.In)
}

// TopologyComment starts the topology.yaml of a virga directory.
const TopologyComment = `# The cluster: its nodes, their drives and the settings of each module.
# The nodes of a real cluster also have an address, an id for each drive, and the settings to
# install IncusOS with, under hardware. virga incusos media --help lists them with an example.
`

// imagePattern is the line of a .gitignore that ignores the images virga incusos media writes, which may hold a key or a password.
const imagePattern = "*.img"

// ignoreImages appends imagePattern to dir's .gitignore, which it creates when there is none, unless a line of the file is the pattern.
func ignoreImages(dir string) error {
	path := filepath.Join(dir, ".gitignore")

	content, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	for line := range strings.Lines(string(content)) {
		// As git reads it, without the spaces and the carriage return at its end.
		if strings.TrimRight(line, " \r\n") == imagePattern {
			return nil
		}
	}

	added := "# virga\n" + imagePattern + "\n"
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		added = "\n" + added
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}

	_, err = f.WriteString(added)

	return errors.Join(err, f.Close())
}

// files are the virga directory's files by name.
func (o InitOptions) files() (map[string][]byte, error) {
	data := struct {
		Module, Go, Version, Replace string
		Modules                      []string
		Imports                      []string // the packages of Virga that main.go imports, sorted
	}{Module: o.Name + "/virga", Go: goVersion(), Version: o.Version, Modules: o.Modules}

	data.Imports = slices.Sorted(slices.Values(slices.Concat([]string{"cluster", "incusos", "layer", "module"}, o.Modules)))

	if o.Replace != "" {
		path, err := checkoutPath(o.Replace)
		if err != nil {
			return nil, err
		}

		// go.mod takes a Go string literal, and any version of a replaced module.
		data.Version, data.Replace = "v0.0.0", strconv.Quote(path)
	}

	parsed, err := template.ParseFS(templates, "template/*.tmpl")
	if err != nil {
		return nil, err
	}

	files := map[string][]byte{}

	for _, t := range parsed.Templates() {
		var out strings.Builder

		err = t.Execute(&out, data)
		if err != nil {
			return nil, err
		}

		files[strings.TrimSuffix(t.Name(), ".tmpl")] = []byte(out.String())
	}

	if o.Topology != nil {
		files["topology.yaml"] = o.Topology

		return files, nil
	}

	top := topology.Reference()
	top.Name = o.Name

	document, err := top.YAML()
	if err != nil {
		return nil, err
	}

	files["topology.yaml"] = slices.Concat([]byte(TopologyComment), document)

	return files, nil
}

// checkoutPath is the absolute path of the Virga checkout in dir.
func checkoutPath(dir string) (string, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}

	goMod, err := os.ReadFile(filepath.Join(path, "go.mod"))
	if err != nil || modulePath(goMod) != Own {
		return "", fmt.Errorf("%s %w", path, ErrNotCheckout)
	}

	return path, nil
}

// goVersion is the Go version of the running binary, as a go.mod names it.
func goVersion() string {
	version, _, _ := strings.Cut(strings.TrimPrefix(runtime.Version(), "go"), " ")
	version, _, _ = strings.Cut(version, "-")

	return version
}
