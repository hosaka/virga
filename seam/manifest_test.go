package seam_test

import (
	"io/fs"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/seam"
)

// environment is an environment file at each path, written with the environment's name.
func environment(paths ...string) []seam.File {
	files := make([]seam.File, len(paths))
	for i, p := range paths {
		files[i] = seam.File{Path: p, Write: seam.NamedWriter}
	}

	return files
}

// files are the entries of plain files at paths.
func files(paths ...string) []seam.Entry {
	entries := make([]seam.Entry, len(paths))
	for i, p := range paths {
		entries[i] = seam.Entry{Path: p, Mode: 0o644}
	}

	return entries
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want one with %q", err, want)
	}
}

func TestValidate(t *testing.T) {
	tests := map[string]struct {
		manifest seam.Manifest
		want     string
	}{
		"absolute root":       {seam.Manifest{Root: "/srv/root"}, `root "/srv/root"`},
		"path that climbs":    {seam.Manifest{Environment: environment("../x.auto.tfvars")}, `environment file "../x.auto.tfvars"`},
		"placement not clean": {seam.Manifest{Placement: "./p.auto.tfvars"}, `placement file "./p.auto.tfvars"`},
		"root with a slash":   {seam.Manifest{Root: "infra/"}, `root "infra/" has to be written "infra"`},
		"no writer":           {seam.Manifest{Environment: []seam.File{{Path: "x.auto.tfvars"}}}, "x.auto.tfvars has no Write"},
		"path twice":          {seam.Manifest{Environment: environment("x.auto.tfvars", "x.auto.tfvars")}, "names x.auto.tfvars twice"},
		"placement as environment": {
			seam.Manifest{Placement: "x.auto.tfvars", Environment: environment("x.auto.tfvars")},
			"names x.auto.tfvars twice",
		},
		"provider with a version": {seam.Manifest{Providers: []string{"lxc/incus", "lxc/incus ~> 1.2"}}, `provider "lxc/incus ~> 1.2" isn't a source`},
		"provider by URL":         {seam.Manifest{Providers: []string{"https://github.com/lxc/terraform-provider-incus"}}, "isn't a source"},
		"provider without a name": {seam.Manifest{Providers: []string{"lxc/"}}, `provider "lxc/" isn't a source`},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wantError(t, tc.manifest.Validate(), tc.want)
		})
	}

	valid := seam.Manifest{Root: "infra", Placement: "p.auto.tfvars", Environment: environment("e.auto.tfvars", "envs/x.auto.tfvars")}
	must(t, valid.Validate())

	valid.Providers = []string{"lxc/incus", "registry.terraform.io/acme/dns", "random"}
	must(t, valid.Validate())
	must(t, seam.Manifest{}.Validate())
}

func TestCheckFindsAForgottenFile(t *testing.T) {
	named := files("environment.auto.tfvars", "placement.auto.tfvars")
	manifest := seam.Manifest{Placement: "placement.auto.tfvars", Environment: environment("environment.auto.tfvars")}
	must(t, manifest.Check(append(files("modules/app/y.auto.tfvars"), named...)))

	forgotten := func(path string) string {
		return path + " holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it"
	}

	for _, path := range []string{"extra.auto.tfvars", "terraform.tfvars", "terraform.tfvars.json", "x.auto.tfvars.json"} {
		err := manifest.Check(append(files(path), named...))
		if err == nil || err.Error() != forgotten(path) {
			t.Errorf("Check = %v, want %q", err, forgotten(path))
		}
	}

	manifest.Environment = environment("environments.auto.tfvars")
	wantError(t, manifest.Check(named), forgotten("environment.auto.tfvars"))

	below := seam.Manifest{Root: "infra"}
	must(t, below.Check(files("infra/main.tf", "x.auto.tfvars")))
	wantError(t, below.Check(files("infra/x.auto.tfvars")), forgotten("infra/x.auto.tfvars"))
}

func TestCheckNeedsThePlacementFile(t *testing.T) {
	manifest := seam.Manifest{Placement: "placement.auto.tfvars", Environment: environment("ignored.auto.tfvars")}

	must(t, manifest.Check(files("placement.auto.tfvars")))
	wantError(t, manifest.Check(files("main.tf")), "git doesn't list placement.auto.tfvars")
}

func TestCheckNeedsAFileInTheRoot(t *testing.T) {
	entries := append(files("envs/prod/terraform.tfvars"), seam.Entry{Path: "envs/current", Mode: fs.ModeSymlink, Link: "prod"})

	wantError(t, seam.Manifest{Root: "envs/current"}.Check(entries), "git lists no file under envs/current")
}

func TestCheckNeedsRealPaths(t *testing.T) {
	entries := append(files("prod/app/main.tf", "prod/e.auto.tfvars"),
		seam.Entry{Path: "envs", Mode: fs.ModeSymlink, Link: "prod"},
		seam.Entry{Path: "p.auto.tfvars", Mode: fs.ModeSymlink, Link: "prod/e.auto.tfvars"})

	through := func(path string) string {
		return path + " is reached through the link envs, and the seam manifest names real paths"
	}

	tests := map[string]struct {
		manifest seam.Manifest
		want     string
	}{
		"environment file through a link": {seam.Manifest{Environment: environment("envs/e.auto.tfvars")}, through("envs/e.auto.tfvars")},
		"placement file through a link":   {seam.Manifest{Placement: "envs/e.auto.tfvars"}, through("envs/e.auto.tfvars")},
		"root through a link":             {seam.Manifest{Root: "envs/app"}, through("envs/app")},
		"environment file is a link":      {seam.Manifest{Environment: environment("p.auto.tfvars")}, "p.auto.tfvars is a link, and the seam manifest names real paths"},
		"environment file is a directory": {seam.Manifest{Environment: environment("prod")}, "prod is a directory"},
		"placement file is a link":        {seam.Manifest{Placement: "p.auto.tfvars"}, "p.auto.tfvars, the seam manifest's placement file, is a link"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wantError(t, tc.manifest.Check(entries), tc.want)
		})
	}
}

func TestStagedLeavesOutTheEnvironmentAndTheAdapter(t *testing.T) {
	manifest := seam.Manifest{
		Root:        "infra",
		Placement:   "placement.auto.tfvars",
		Environment: environment("environment.auto.tfvars"),
	}

	entries := files(
		"environment.auto.tfvars", "infra/environment.auto.tfvars", "infra/main.tf", "infra/placement.auto.tfvars",
		"virga.md", "virga/go.mod", "virga/sub/main.go",
	)

	wantPaths(t, manifest.Staged(entries, "virga"),
		"environment.auto.tfvars", "infra/main.tf", "infra/placement.auto.tfvars", "virga.md")
}

func TestPackages(t *testing.T) {
	manifest := seam.Manifest{Environment: []seam.File{
		{Path: "a", Write: seam.NamedWriter},
		{Path: "b", Write: seam.ClosureWriter},
	}}

	got := manifest.Packages()
	if !slices.Equal(got, []string{"hosaka.cc/virga/seam"}) {
		t.Fatalf("Packages = %q", got)
	}

	// The runtime escapes a dot in a path's last element.
	escaped := seam.PackageOf("example.test/x/my%2epkg.environment")
	if escaped != "example.test/x/my.pkg" {
		t.Fatalf("PackageOf = %q", escaped)
	}
}
