// Command virga launches the build of the virga directory it finds, else it is Virga with its own modules and the reference topology.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/internal/start"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

func main() {
	cwd, err := os.Getwd()
	if err == nil {
		dir, found := adapter.Find(cwd)
		if found {
			os.Exit(launch(dir))
		}
	}

	// A virga that started this process may have set it.
	_ = os.Unsetenv(adapter.DirEnv)

	start.Run(cli.Config{
		Modules:  []module.Module{incusos.Module{}, cluster.Module{}},
		Layers:   []layer.Layer{cluster.Clustered},
		Topology: topology.Reference(),
		Import:   importTopology,
	})
}

// launch builds dir and executes the build in this process's place. It returns only when that fails, with the exit code.
func launch(dir string) int {
	binary, err := adapter.Build(context.Background(), dir, adapter.CacheDir(), os.Stderr)

	switch {
	case errors.Is(err, adapter.ErrNoGo):
		_, _ = fmt.Fprintf(os.Stderr, "virga: building %s needs the go tool on PATH\n", dir)

		return 2
	case err != nil:
		_, _ = fmt.Fprintf(os.Stderr, "virga: building %s: %v\n", dir, err)

		return 1
	}

	// Set and not appended, since a process reads the first of two values.
	err = os.Setenv(adapter.DirEnv, dir)
	if err == nil {
		err = syscall.Exec(binary, os.Args, os.Environ())
	}

	_, _ = fmt.Fprintf(os.Stderr, "virga: running %s: %v\n", binary, err)

	return 1
}
