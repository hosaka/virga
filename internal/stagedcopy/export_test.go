package stagedcopy

import (
	"hosaka.cc/virga/seam"
)

// LocalEnvVars are the variables List drops from git's environment.
var LocalEnvVars = localEnvVars

// NamedWriter is a writer declared in this package.
func NamedWriter(f seam.Facts) ([]byte, error) { return []byte(f.Name), nil }

// ClosureWriter is a writer whose function has no name of its own.
var ClosureWriter = func(f seam.Facts) ([]byte, error) { return []byte(f.Name), nil }

// PackageOf is the import path in a function's name as the runtime has it.
var PackageOf = packageOf
