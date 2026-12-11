package cli

import (
	_ "embed"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/cliout"
	"github.com/djapy/spec-delivery/internal/feature"
	"github.com/djapy/spec-delivery/internal/ops"
)

//go:embed guides/feature.md
var featureGuide string

//go:embed guides/change.md
var changeGuide string

func newFeatureCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "feature", Short: "Продуктовые задачи и их проработка"}
	cmd.AddCommand(newFeatureStatusCmd(), newFeatureGuideCmd())
	return cmd
}

func newFeatureStatusCmd() *cobra.Command {
	var root string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "status [имя]",
		Short: "Показать постановку, изменения и принятые шаги",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runFeatureStatus(cmd, args, root, asJSON)
		},
	}
	cmd.Flags().StringVar(&root, flagRoot, "", usageRoot)
	cmd.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)
	return cmd
}

func runFeatureStatus(cmd *cobra.Command, args []string, root string, asJSON bool) error {
	result, err := ops.FeatureStatus(cmd.Context(), root, args...)
	if result.Features != nil {
		if writeErr := writeFeatures(cmd, result.Root, result.Features, asJSON); writeErr != nil {
			return writeErr
		}
	}
	if err != nil {
		return ExitError{Code: ops.Code(err), Err: err}
	}
	return nil
}

func writeFeatures(cmd *cobra.Command, root string, features []feature.Overview, asJSON bool) error {
	var err error
	out := cmd.OutOrStdout()
	if asJSON {
		err = cliout.FeatureJSON(out, root, features)
	} else {
		err = cliout.FeatureStatus(out, features)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func newFeatureGuideCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "guide feature|change",
		Short: "Показать руководство по проработке",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var guide string
			switch args[0] {
			case "feature":
				guide = featureGuide
			case "change":
				guide = changeGuide
			default:
				return exitf(CodeUsage, "неизвестная тема %q, допустимые темы — feature и change", args[0])
			}
			if _, err := fmt.Fprint(cmd.OutOrStdout(), guide); err != nil {
				return ExitError{Code: CodeIOError, Err: err}
			}
			return nil
		},
	}
}
