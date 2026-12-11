package agents

import (
	"context"
	_ "embed"
)

//go:embed omp.tmpl
var ompSource string

var ompExtension = extensionTemplate("omp", ompSource)

type OMPExecutor struct {
	SDD string
}

func (o OMPExecutor) Preflight(ctx context.Context) error {
	return extensionPreflight(ctx, OMP, o.SDD, "omp/18.2.6")
}

func (o OMPExecutor) Launch(ctx context.Context, req Request) (Result, error) {
	extension, err := writeExtension(OMP, o.SDD, req, ompExtension)
	if err != nil {
		return Result{}, err
	}
	args := ompArgs(extension, req.Model)
	res, err := launchExtensionAgent(ctx, OMP, args, req)
	return res, err
}

func ompArgs(extension, model string) []string {
	args := []string{"--print", "--mode=json", "--no-session", "--no-extensions", "-e", extension}
	if model != "" {
		args = append(args, "--model="+model)
	}
	return args
}
