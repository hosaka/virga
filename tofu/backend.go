package tofu

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

// overrideName is the name of Virga's override file, without its extension.
const overrideName = "virga_override"

// extensions are those of the files tofu loads from the root.
var extensions = []string{".tf", ".tofu", ".tf.json", ".tofu.json"}

// terraformSchema finds a file's terraform blocks, and backendSchema what sets a backend in one.
var (
	terraformSchema = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "terraform"}}}
	backendSchema   = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "backend", LabelNames: []string{"type"}}, {Type: "cloud"}}}
)

// refuseOverrides refuses a root with an override file of Virga's name, or one that sets a backend or can't be read.
func refuseOverrides(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		name := entry.Name()
		stem, override := overrideStem(name)

		switch {
		case !override:
			continue
		case stem == overrideName:
			return fmt.Errorf("the repository's root has a %s, and the name %s is for the file Virga writes there. Rename it", name, overrideName)
		case entry.IsDir():
			continue
		}

		sets, err := setsBackend(filepath.Join(root, name))
		if err != nil {
			return fmt.Errorf("%s can't be read as an override file: %w", name, err)
		}

		if sets {
			return fmt.Errorf("%s sets a backend in an override file, which would take the place of Virga's local one. Keep the backend in the root's own files", name)
		}
	}

	return nil
}

// overrideStem is name without its extension, and whether tofu merges a file of that name over the root's others.
func overrideStem(name string) (stem string, override bool) {
	for _, extension := range extensions {
		stem, found := strings.CutSuffix(name, extension)
		if found {
			return stem, stem == "override" || strings.HasSuffix(stem, "_override")
		}
	}

	return "", false
}

// setsBackend reports whether the file at path has a backend or a cloud block in a terraform block, read as tofu reads it.
func setsBackend(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}

	parse := hclparse.NewParser().ParseHCL
	if strings.HasSuffix(path, ".json") {
		parse = hclparse.NewParser().ParseJSON
	}

	file, diags := parse(data, filepath.Base(path))
	if diags.HasErrors() {
		return false, diags
	}

	content, _, diags := file.Body.PartialContent(terraformSchema)
	if diags.HasErrors() {
		return false, diags
	}

	for _, block := range content.Blocks {
		settings, _, diags := block.Body.PartialContent(backendSchema)
		if diags.HasErrors() {
			return false, diags
		}

		if len(settings.Blocks) > 0 {
			return true, nil
		}
	}

	return false, nil
}

// writeOverride writes the override file that has tofu keep the root's state in the file state.
func writeOverride(root, state string) error {
	override := hclwrite.NewEmptyFile()
	override.Body().AppendNewBlock("terraform", nil).Body().AppendNewBlock("backend", []string{"local"}).Body().SetAttributeValue("path", cty.StringVal(state))

	return os.WriteFile(filepath.Join(root, overrideName+".tf"), override.Bytes(), 0o600)
}

// checkBackend fails unless the backend that tofu's init recorded in dataDir is the local one with its state in the file state. It names the type alone, since a backend's configuration may hold a password.
func checkBackend(dataDir, state string) error {
	data, err := os.ReadFile(filepath.Join(dataDir, "terraform.tfstate"))
	if err != nil {
		return fmt.Errorf("the backend tofu chose can't be read, so nothing was applied: %w", err)
	}

	var record struct {
		Backend struct {
			Type   string `json:"type"`
			Config struct {
				Path string `json:"path"`
			} `json:"config"`
		} `json:"backend"`
	}

	err = json.Unmarshal(data, &record)
	if err != nil {
		return fmt.Errorf("the backend tofu chose can't be read, so nothing was applied: %w", err)
	}

	if record.Backend.Type != "local" || record.Backend.Config.Path != state {
		return fmt.Errorf("tofu chose the backend %s, not Virga's local one, so nothing was applied", record.Backend.Type)
	}

	return nil
}
