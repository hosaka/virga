package tofu

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

// lockFile is tofu's dependency lock file, in the root.
const lockFile = ".terraform.lock.hcl"

// What tofu providers prints in front of a source that names no registry, and the provider that is part of tofu.
const (
	defaultRegistry = "registry.opentofu.org/"
	builtIn         = "terraform.io/builtin/terraform"
)

// refuseProviders refuses a root that needs a provider w doesn't name, for its own code, a module's or a resource in state, before tofu fetches any.
func refuseProviders(ctx context.Context, a *plan.Action, w *seam.Workspace, state []byte) error {
	needed, err := neededProviders(ctx, a, w, state)
	if err != nil {
		return err
	}

	for _, source := range needed {
		named := func(name string) bool { return strings.EqualFold(qualified(name), source) }
		if source != builtIn && !slices.ContainsFunc(w.Providers, named) {
			return fmt.Errorf("the root needs the provider %s, and the seam manifest doesn't name it, so nothing was applied. Name it in Providers once its settings come from an environment file", strings.TrimPrefix(source, defaultRegistry))
		}
	}

	return nil
}

// qualified is a provider's source with the registry and the namespace that tofu takes for one without.
func qualified(source string) string {
	switch strings.Count(source, "/") {
	case 0:
		return defaultRegistry + "hashicorp/" + source
	case 1:
		return defaultRegistry + source
	default:
		return source
	}
}

// neededProviders is what tofu providers answers for the root and state. tofu answers once an init has chosen the backend and installed the modules, so this runs one that looks for providers in an empty directory, and fails for a root that needs any. It works in a directory of its own, since a later init would look there too, and removes it.
func neededProviders(ctx context.Context, a *plan.Action, w *seam.Workspace, state []byte) (sources []string, err error) {
	dir := filepath.Join(w.Scratch, "providers")
	none, file := filepath.Join(dir, "none"), filepath.Join(dir, "terraform.tfstate")

	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	err = os.MkdirAll(none, 0o700)
	if err != nil {
		return nil, err
	}

	if len(state) > 0 {
		err = writeState(file, state)
		if err != nil {
			return nil, err
		}
	}

	err = writeOverride(w.Root, file)
	if err != nil {
		return nil, err
	}

	env, err := environment(w, filepath.Join(dir, "data"))
	if err != nil {
		return nil, err
	}

	// With a lock file tofu providers wants the plugins it names to be there.
	lock, aside := filepath.Join(w.Root, lockFile), filepath.Join(dir, lockFile)

	err = os.Rename(lock, aside)

	switch {
	case err == nil:
		defer func() { err = errors.Join(err, os.Rename(aside, lock)) }()
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}

	a.Log("tofu apply: asking tofu which providers the root needs, after an init that finds none and fails")

	_, initErr := run(ctx, a, w.Root, env, "init", "-input=false", "-no-color", "-plugin-dir="+none)

	lines, err := run(ctx, a, w.Root, env, "providers", "-no-color")
	if err != nil {
		// Either may have the cause, since the init fails for every root that needs a provider.
		return nil, errors.Join(initErr, err)
	}

	sources = sourcesIn(lines)
	if len(sources) == 0 && initErr != nil {
		return nil, fmt.Errorf("tofu providers names none, though tofu init looked for one, so nothing was applied: %w", initErr)
	}

	return sources, nil
}

// sourcesIn are the sources in what tofu providers printed, a line such as "├── provider[registry.opentofu.org/lxc/incus] ~> 1.2" for each.
func sourcesIn(lines []string) []string {
	var sources []string

	for _, line := range lines {
		_, after, _ := strings.Cut(line, "provider[")

		source, _, found := strings.Cut(after, "]")
		if found {
			sources = append(sources, source)
		}
	}

	return sources
}
