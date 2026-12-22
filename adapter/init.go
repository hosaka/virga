package adapter

import (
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
	"strconv"
	"strings"
	"text/template"

	"hosaka.cc/virga/topology"
)

var (
	// ErrExists means there is a virga directory already.
	ErrExists = errors.New("exists already")

	// ErrName means a topology can't have the name given.
	ErrName = errors.New("can't name a topology, which has lower-case letters, digits and hyphens and starts with a letter or a digit")

	// ErrNotCheckout means a directory isn't a checkout of Virga.
	ErrNotCheckout = errors.New("isn't a checkout of " + Own)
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
}

// Init creates In/virga with one passing scenario and tidies its go.mod. When it fails it leaves no directory it made.
func Init(ctx context.Context, o InitOptions) (err error) {
	if !topologyName.MatchString(o.Name) {
		return fmt.Errorf("%q %w", o.Name, ErrName)
	}

	files, err := o.files()
	if err != nil {
		return err
	}

	goTool, err := exec.LookPath("go")
	if err != nil {
		return ErrNoGo
	}

	dir := filepath.Join(o.In, "virga")

	err = os.Mkdir(dir, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s %w", dir, ErrExists)
	}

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

	cmd := exec.CommandContext(ctx, goTool, "mod", "tidy")
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = o.Stderr, o.Stderr

	err = cmd.Run()
	if err != nil {
		return fmt.Errorf("go mod tidy: %w", err)
	}

	return nil
}

// files are the virga directory's files by name.
func (o InitOptions) files() (map[string][]byte, error) {
	data := struct{ Module, Go, Version, Replace string }{Module: o.Name + "/virga", Go: goVersion(), Version: o.Version}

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

	top := topology.Reference()
	top.Name = o.Name

	files["topology.yaml"], err = top.YAML()
	if err != nil {
		return nil, err
	}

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
