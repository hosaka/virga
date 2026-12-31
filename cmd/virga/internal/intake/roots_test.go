package intake_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"hosaka.cc/virga/cmd/virga/internal/intake"
)

var members = []string{"node-1", "node-2", "node-3"}

// isolate keeps the developer's git configuration out of the test and of Roots.
func isolate(t *testing.T) {
	t.Helper()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	// A git hook sets these, and with them the test would write to the developer's index.
	for _, name := range []string{"GIT_DIR", "GIT_INDEX_FILE"} {
		t.Setenv(name, "") // restores the value after the test

		err := os.Unsetenv(name)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, content := range files {
		path := filepath.Join(dir, name)

		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err != nil {
			t.Fatal(err)
		}

		err = os.WriteFile(path, []byte(content), 0o644)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// repository is a repository whose index has every file that it doesn't ignore.
func repository(t *testing.T, files map[string]string) string {
	t.Helper()
	isolate(t)

	dir := t.TempDir()
	write(t, dir, files)
	git(t, dir, "init", "--quiet", "--initial-branch=main")
	git(t, dir, "add", "--all")

	return dir
}

// unreadable makes a read of each file fail.
func unreadable(t *testing.T, dir string, names ...string) {
	t.Helper()

	if os.Getuid() == 0 {
		t.Skip("root reads a file of mode 0000, so it can't show that a file isn't read")
	}

	for _, name := range names {
		err := os.Chmod(filepath.Join(dir, name), 0)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func expect(t *testing.T, dir string, want ...intake.Root) {
	t.Helper()

	got, tracked, err := intake.Roots(t.Context(), dir, members)
	if err != nil {
		t.Fatal(err)
	}

	if !tracked {
		t.Error("tracked is false")
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func TestRootsLeaveOutLocalModules(t *testing.T) {
	dir := repository(t, map[string]string{
		"main.tf":           `module "a" { source = "./modules/a" }` + "\n" + `module "r" { source = "hashicorp/consul/aws" }`,
		"modules/a/main.tf": `module "b" { source = "../b" }`,
		"modules/b/main.tf": `resource "incus_instance" "x" {}`,
	})

	expect(t, dir, intake.Root{Path: "."})
}

func TestRootsAreEveryDirectoryThatNothingNames(t *testing.T) {
	dir := repository(t, map[string]string{
		"main.tf":        "",
		"other/main.tf":  "",
		"tofu/main.tofu": `module "s" { source = "../shared" }`,
		"shared/main.tf": "",
		"docs/notes.md":  "",
		"json/a.tf.json": "{}",
	})

	expect(t, dir,
		intake.Root{Path: "."},
		intake.Root{Path: "json", Unread: []string{"json/a.tf.json"}},
		intake.Root{Path: "other"},
		intake.Root{Path: "tofu"},
	)
}

func TestRootsOfARepositoryOfJSONAlone(t *testing.T) {
	dir := repository(t, map[string]string{"main.tf.json": "{}", "lab/main.tofu.json": "{}"})

	expect(t, dir,
		intake.Root{Path: ".", Unread: []string{"main.tf.json"}},
		intake.Root{Path: "lab", Unread: []string{"lab/main.tofu.json"}},
	)
}

func TestRootsNameALocalModuleWithoutListedCode(t *testing.T) {
	dir := repository(t, map[string]string{
		".gitignore":             "ignored/\n",
		"envs/prod/main.tf":      `module "up" { source = "../../../modules" }` + "\n" + `module "a" { source = "./a" }`,
		"envs/prod/a/main.tf":    `module "i" { source = "../ignored" }` + "\n" + `module "e" { source = "../empty" }`,
		"envs/prod/ignored/x.tf": "",
		"envs/prod/empty/x.md":   "",
	})

	expect(t, filepath.Join(dir, "envs"), intake.Root{Path: "prod", Unread: []string{"../../modules", "prod/empty", "prod/ignored"}})
}

func TestRootsNameAModuleInASubmodule(t *testing.T) {
	dir := repository(t, map[string]string{"main.tf": `module "s" { source = "./sub" }`})

	sub := filepath.Join(dir, "sub")
	write(t, sub, map[string]string{"main.tf": `resource "incus_storage_pool" "x" {}`})
	git(t, sub, "init", "--quiet", "--initial-branch=main")
	git(t, sub, "add", "--all")
	git(t, sub, "-c", "user.name=test", "-c", "user.email=test@example.test", "commit", "--quiet", "--message=sub")
	git(t, dir, "add", "sub")

	expect(t, dir, intake.Root{Path: ".", Unread: []string{"sub"}})
}

func TestRootsNameAModuleThatIsALinkToADirectory(t *testing.T) {
	dir := repository(t, map[string]string{
		"main.tf":            `module "l" { source = "./link" }` + "\n" + `module "n" { source = "./through/inner" }`,
		"lib/main.tf":        `resource "incus_storage_pool" "x" {}`,
		"more/inner/main.tf": "",
	})

	for name, target := range map[string]string{"link": "lib", "through": "more"} {
		err := os.Symlink(target, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
	}

	git(t, dir, "add", "--all")

	expect(t, dir, intake.Root{Path: ".", Unread: []string{"link", "through/inner"}})
}

func TestRootsNameAListedFileThatCannotBeRead(t *testing.T) {
	dir := repository(t, map[string]string{"main.tf": "", "closed.tf": ""})
	unreadable(t, dir, "closed.tf")

	expect(t, dir, intake.Root{Path: ".", Unread: []string{"closed.tf"}})
}

func TestRootsReportWhatTheCodeNeeds(t *testing.T) {
	dir := repository(t, map[string]string{
		"terraform.tfvars":      "a = 1",
		"terraform.tfvars.json": "{}",
		"lab.auto.tfvars":       "b = 2",
		"lab.auto.tfvars.json":  "{}",
		"other.tfvars":          "c = 3",
		"versions.tf": `terraform {
  required_providers {
    random = "~> 3.0"
    incus = {
      source  = "lxc/incus"
      version = "~> 1.0"
    }
  }
}
`,
		"main.tf": `module "a" { source = "./modules/a" }

resource "incus_instance" "x" {
  target  = "node-1"
  members = ["node-2", "node-2"]
  name    = "node-1-web"
  other   = "${var.prefix}node-3"
}

locals { unused = "node-3" }
`,
		"modules/a/main.tf": `resource "incus_storage_pool" "data" {
  dynamic "x" {
    for_each = { "node-3" = 1 }
    content {}
  }
}
`,
		"modules/a/versions.tf":    "terraform {\n  required_providers {\n    null = { source = \"hashicorp/null\" }\n  }\n}\n",
		"modules/a/in.auto.tfvars": "d = 4",
	})

	expect(t, dir, intake.Root{
		Path:        ".",
		ValueFiles:  []string{"lab.auto.tfvars", "lab.auto.tfvars.json", "terraform.tfvars", "terraform.tfvars.json"},
		Providers:   []string{"hashicorp/null", "hashicorp/random", "lxc/incus"},
		MemberNames: []string{"main.tf:4", "main.tf:5", "modules/a/main.tf:3"},
		PoolFiles:   []string{"modules/a/main.tf"},
	})
}

func TestRootsNameIgnoredValueFilesAndOpenNoOther(t *testing.T) {
	dir := repository(t, map[string]string{
		".gitignore":          "secrets.auto.tfvars\nterraform.tfstate*\n*.log\nlocal.tf\n",
		"main.tf":             "",
		"secrets.auto.tfvars": `token = "secret-value-1"`,
		"terraform.tfstate":   "secret-value-2",
		"debug.log":           "",
		"local.tf":            `resource "incus_storage_pool" "x" {}`,
	})
	write(t, dir, map[string]string{
		"new.tf":                  `resource "incus_storage_pool" "x" {}`,
		"new.auto.tfvars":         "",
		"tracked.tfstate":         "secret-value-3",
		"terraform.tfstate.d/s/x": "",
	})
	git(t, dir, "add", "tracked.tfstate")
	unreadable(t, dir, "secrets.auto.tfvars", "terraform.tfstate", "tracked.tfstate", "local.tf", "new.tf", "new.auto.tfvars")

	expect(t, dir, intake.Root{Path: ".", Ignored: []string{"secrets.auto.tfvars"}})
}

func TestRootsNameFilesThatAreNotRead(t *testing.T) {
	dir := repository(t, map[string]string{
		"main.tf":            `module "a" { source = "./a" }`,
		"broken.tf":          `resource "incus_storage_pool" "x" {`,
		"gone.tf":            "",
		"extra.tf.json":      "{}",
		"a/more.tofu.json":   "{}",
		"a/main.tf":          "",
		"a/b/unused.tf.json": "{}",
	})

	err := os.Remove(filepath.Join(dir, "gone.tf"))
	if err != nil {
		t.Fatal(err)
	}

	expect(t, dir,
		intake.Root{Path: ".", Unread: []string{"a/more.tofu.json", "broken.tf", "extra.tf.json"}},
		intake.Root{Path: "a/b", Unread: []string{"a/b/unused.tf.json"}},
	)
}

func TestRootsFollowNoLinkToAFileThatGitDoesNotList(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, map[string]string{"pool.tf": `resource "incus_storage_pool" "x" {}`})

	dir := repository(t, map[string]string{
		"shared/versions.txt": "",
		"shared/pool.tf":      `resource "incus_storage_pool" "x" {}`,
		"root/main.tf":        `module "s" { source = "../shared" }`,
	})

	for name, target := range map[string]string{"root/listed.tf": "../shared/pool.tf", "root/out.tf": filepath.Join(outside, "pool.tf")} {
		err := os.Symlink(target, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
	}

	git(t, dir, "add", "--all")

	expect(t, dir, intake.Root{Path: "root", PoolFiles: []string{"root/listed.tf", "shared/pool.tf"}, Unread: []string{"root/out.tf"}})
}

func TestRootsOfADirectoryThatGitDoesNotTrack(t *testing.T) {
	isolate(t)

	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	write(t, dir, map[string]string{"main.tf": ""})

	for _, state := range []string{"no repository", "nothing added"} {
		got, tracked, err := intake.Roots(t.Context(), dir, members)
		if err != nil || tracked || got != nil {
			t.Errorf("%s: got %v, %v, %v", state, got, tracked, err)
		}

		git(t, dir, "init", "--quiet", "--initial-branch=main")
	}
}

func TestRootsBelowTheRootOfTheRepository(t *testing.T) {
	dir := repository(t, map[string]string{
		".gitignore":                 "*.secret.auto.tfvars\n",
		"main.tf":                    `resource "incus_storage_pool" "x" {}`,
		"top.secret.auto.tfvars":     "",
		"infra/main.tf":              "",
		"infra/a.secret.auto.tfvars": "",
		"infra/lab/main.tf":          `resource "incus_instance" "x" { target = "node-1" }`,
	})

	expect(t, filepath.Join(dir, "infra"),
		intake.Root{Path: ".", Ignored: []string{"a.secret.auto.tfvars"}},
		intake.Root{Path: "lab", MemberNames: []string{"lab/main.tf:1"}},
	)
}
