package seam

// LocalEnvVars are the variables List drops from git's environment.
var LocalEnvVars = localEnvVars

// NamedWriter is a writer declared in this package.
func NamedWriter(f Facts) ([]byte, error) { return []byte(f.Name), nil }

// ClosureWriter is a writer whose function has no name of its own.
var ClosureWriter = func(f Facts) ([]byte, error) { return []byte(f.Name), nil }
