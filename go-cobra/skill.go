package kitupcobra

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	kitup "github.com/lathe-cli/kitup/go"
	"github.com/spf13/cobra"
)

type Options struct {
	AppID        string
	SkillName    string
	Bundle       kitup.SkillBundle
	DefaultScope kitup.Scope
	Home         string
	CWD          string
	HostsFile    string
	CurrentAgent string
	StdinTTY     bool
	In           io.Reader
	Out          io.Writer
	Err          io.Writer
}

func NewSkillCommand(opts Options) *cobra.Command {
	cmd := &cobra.Command{
		Use:          kitup.InstallUX.SkillUse,
		Short:        kitup.InstallUX.SkillShort,
		SilenceUsage: true,
	}
	cmd.AddCommand(NewInstallCommand(opts), NewStatusCommand(opts), NewUninstallCommand(opts))
	return cmd
}

type lifecycleFlags struct {
	values     kitup.InstallFlagValues
	jsonOutput bool
}

func (f *lifecycleFlags) bind(cmd *cobra.Command, opts Options) {
	f.values.ScopeSet = true
	cmd.Flags().StringVar(&f.values.Scope, "scope", defaultScope(opts), kitup.InstallUX.ScopeFlag)
	cmd.Flags().StringArrayVar(&f.values.Agents, "agent", nil, kitup.InstallUX.AgentFlag)
	cmd.Flags().BoolVar(&f.jsonOutput, "json", false, "Write a structured JSON report")
}

func (f lifecycleFlags) parse() (kitup.ParsedInstallFlags, error) {
	parsed := kitup.ParseInstallFlags(f.values)
	return parsed, kitup.InstallFlagError(parsed.Errors)
}

func (f lifecycleFlags) status(opts Options, parsed kitup.ParsedInstallFlags) (kitup.StatusOptions, kitup.StatusReport, error) {
	selected, err := lifecycleAgents(opts, parsed.Scope, parsed.Agents, len(f.values.Agents) > 0)
	if err != nil {
		return kitup.StatusOptions{}, kitup.StatusReport{}, err
	}
	query := kitup.StatusOptions{
		BaseOptions: baseOptions(opts),
		AppID:       opts.AppID,
		SkillName:   opts.SkillName,
		Scope:       parsed.Scope,
		Agents:      selected,
	}
	report, err := kitup.StatusBundledSkill(query)
	return query, report, err
}

func NewStatusCommand(opts Options) *cobra.Command {
	var flags lifecycleFlags
	cmd := &cobra.Command{
		Use:          "status",
		Short:        "Show bundled Agent Skill status",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			parsed, err := flags.parse()
			if err != nil {
				return err
			}
			_, report, err := flags.status(opts, parsed)
			if err != nil {
				return err
			}
			if flags.jsonOutput {
				if err := writeJSON(output(cmd, opts), report); err != nil {
					return err
				}
			} else {
				renderStatusReport(output(cmd, opts), report)
			}
			return statusReportError(report)
		},
	}
	flags.bind(cmd, opts)
	return cmd
}

func NewUninstallCommand(opts Options) *cobra.Command {
	var flags lifecycleFlags
	cmd := &cobra.Command{
		Use:          "uninstall",
		Short:        "Uninstall bundled Agent Skill",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			emit := func(report kitup.UninstallReport) error {
				if flags.jsonOutput {
					return writeJSON(output(cmd, opts), report)
				}
				renderUninstallReport(output(cmd, opts), report)
				return nil
			}
			parsed, err := flags.parse()
			if err != nil {
				return err
			}
			in := input(cmd, opts)
			if !parsed.Yes && !isTTY(in, opts.StdinTTY) {
				return errors.New("kitup: uninstall requires --yes when stdin is not a TTY")
			}
			query, status, err := flags.status(opts, parsed)
			if err != nil {
				return err
			}
			missing := status.Missing[:0]
			for _, target := range status.Missing {
				meta, present, err := kitup.ReadInstalledMetadata(target.TargetDir)
				switch {
				case err != nil || (present && meta.SkillName != query.SkillName):
					status.Conflicts = append(status.Conflicts, kitup.TargetStatus{TargetResult: target, Reason: "unmanaged"})
				case !present:
					missing = append(missing, target)
				case meta.AppID != query.AppID:
					status.Conflicts = append(status.Conflicts, kitup.TargetStatus{TargetResult: target, Reason: "owner-mismatch"})
				default:
					status.Installed = append(status.Installed, kitup.InstalledTarget{TargetResult: target, Metadata: meta})
				}
			}
			status.Missing = missing
			if len(status.Conflicts)+len(status.Errors) > 0 {
				report := uninstallReportFromStatus(status)
				if err := emit(report); err != nil {
					return err
				}
				return errors.New("kitup: uninstall has conflicts")
			}
			if len(status.Installed) == 0 {
				return emit(uninstallReportFromStatus(status))
			}
			promptOut := output(cmd, opts)
			if flags.jsonOutput {
				promptOut = errOutput(cmd, opts)
			}
			if !flags.jsonOutput {
				renderStatusReport(promptOut, status)
			}
			if !parsed.Yes {
				confirmed, err := confirmUninstall(promptInput(cmd.Context(), in), promptOut, len(status.Installed))
				if err != nil {
					return err
				}
				if !confirmed {
					_, _ = fmt.Fprintln(promptOut, "Uninstall canceled.")
					if flags.jsonOutput {
						return writeJSON(output(cmd, opts), uninstallReportFromStatus(status))
					}
					return nil
				}
			}
			report, err := kitup.UninstallBundledSkill(kitup.UninstallOptions(query))
			if err != nil {
				return err
			}
			if err := emit(report); err != nil {
				return err
			}
			if len(report.Conflicts)+len(report.Errors) > 0 {
				return errors.New("kitup: uninstall failed")
			}
			return nil
		},
	}
	flags.bind(cmd, opts)
	cmd.Flags().BoolVarP(&flags.values.Yes, "yes", "y", false, "Skip uninstall confirmation")
	return cmd
}

func NewInstallCommand(opts Options) *cobra.Command {
	flags := kitup.InstallFlagValues{}
	var jsonOutput bool

	cmd := &cobra.Command{
		Use:          kitup.InstallUX.InstallUse,
		Short:        kitup.InstallUX.InstallShort,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			flags.ScopeSet = cmd.Flags().Changed("scope")
			parsed := kitup.ParseInstallFlags(flags)
			if err := kitup.InstallFlagError(parsed.Errors); err != nil {
				return err
			}
			in := input(cmd, opts)
			promptOut := output(cmd, opts)
			if jsonOutput {
				promptOut = errOutput(cmd, opts)
			}
			report, err := kitup.RunBundledSkillInstall(kitup.InstallWorkflowOptions{
				InstallOptions: kitup.InstallOptions{
					BaseOptions:   baseOptions(opts),
					AppID:         opts.AppID,
					SkillBundle:   opts.Bundle,
					Scope:         parsed.Scope,
					Agents:        parsed.Agents,
					Force:         parsed.Force,
					InstalledOnly: parsed.InstalledOnly,
				},
				Yes:          parsed.Yes,
				DryRun:       parsed.DryRun,
				StdinTTY:     isTTY(in, opts.StdinTTY),
				CurrentAgent: opts.CurrentAgent,
				DefaultScope: opts.DefaultScope,
				ScopeSet:     parsed.ScopeSet,
				PromptScope:  true,
				In:           promptInput(cmd.Context(), in),
				Out:          promptOut,
				Err:          errOutput(cmd, opts),
			})
			if jsonOutput && (err == nil || len(report.Report.Errors) > 0) {
				if outputErr := writeJSON(output(cmd, opts), report); outputErr != nil {
					return errors.Join(err, outputErr)
				}
			}
			if err != nil {
				return err
			}
			return kitup.InstallWorkflowError(report)
		},
	}
	cmd.Flags().StringVar(&flags.Scope, "scope", "", kitup.InstallUX.ScopeFlag)
	cmd.Flags().StringArrayVar(&flags.Agents, "agent", nil, kitup.InstallUX.AgentFlag)
	cmd.Flags().BoolVar(&flags.DryRun, "dry-run", false, kitup.InstallUX.DryRunFlag)
	cmd.Flags().BoolVarP(&flags.Yes, "yes", "y", false, kitup.InstallUX.YesFlag)
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Write a structured JSON report")
	cmd.Flags().BoolVar(&flags.Force, "force", false, kitup.InstallUX.ForceFlag)
	cmd.Flags().BoolVar(&flags.InstalledOnly, "installed-only", false, kitup.InstallUX.InstalledOnlyFlag)
	return cmd
}

func baseOptions(opts Options) kitup.BaseOptions {
	return kitup.BaseOptions{Home: opts.Home, CWD: opts.CWD, HostsFile: opts.HostsFile}
}

func defaultScope(opts Options) string {
	if opts.DefaultScope == kitup.ProjectScope {
		return string(kitup.ProjectScope)
	}
	return string(kitup.UserScope)
}

func lifecycleAgents(opts Options, scope kitup.Scope, parsed kitup.AgentSelector, explicit bool) (kitup.AgentSelector, error) {
	if explicit || opts.CurrentAgent == "" {
		return parsed, nil
	}
	selection, err := kitup.ResolveInstallSelection(kitup.InstallSelectionOptions{
		BaseOptions:  baseOptions(opts),
		Scope:        scope,
		Agents:       kitup.AutoAgents(),
		Yes:          true,
		CurrentAgent: opts.CurrentAgent,
	})
	if err != nil {
		return kitup.AgentSelector{}, err
	}
	if len(selection.Errors) > 0 {
		return kitup.AgentSelector{}, errors.New("kitup: agent selection failed")
	}
	return kitup.ExplicitAgents(selection.SelectedHostIDs...), nil
}

func statusReportError(report kitup.StatusReport) error {
	if len(report.Conflicts) > 0 {
		return errors.New("kitup: status has conflicts")
	}
	if len(report.Errors) > 0 {
		return errors.New("kitup: status failed")
	}
	return nil
}

func uninstallReportFromStatus(status kitup.StatusReport) kitup.UninstallReport {
	report := kitup.UninstallReport{
		Removed:   []kitup.TargetResult{},
		Skipped:   []kitup.TargetStatus{},
		Conflicts: append([]kitup.TargetStatus{}, status.Conflicts...),
		Errors:    append([]kitup.ReportError{}, status.Errors...),
	}
	for _, target := range status.Missing {
		report.Skipped = append(report.Skipped, kitup.TargetStatus{TargetResult: target, Reason: "missing"})
	}
	return report
}

func confirmUninstall(in io.Reader, out io.Writer, count int) (bool, error) {
	if _, err := fmt.Fprintf(out, "Remove %d installed target(s)? [y/N] ", count); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

func isTTY(in io.Reader, configured bool) bool {
	if configured {
		return true
	}
	file, ok := in.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func writeJSON(out io.Writer, value any) error {
	return json.NewEncoder(out).Encode(value)
}

func renderStatusReport(out io.Writer, report kitup.StatusReport) {
	for _, item := range report.Installed {
		_, _ = fmt.Fprintf(out, "installed\t%s\t%s\n", targetHosts(item.TargetResult), item.TargetDir)
	}
	for _, item := range report.Missing {
		_, _ = fmt.Fprintf(out, "missing\t%s\t%s\n", targetHosts(item), item.TargetDir)
	}
	renderProblems(out, report.Conflicts, report.Errors)
}

func renderUninstallReport(out io.Writer, report kitup.UninstallReport) {
	for _, item := range report.Removed {
		_, _ = fmt.Fprintf(out, "removed\t%s\t%s\n", targetHosts(item), item.TargetDir)
	}
	for _, item := range report.Skipped {
		_, _ = fmt.Fprintf(out, "skipped\t%s\t%s\t%s\n", targetHosts(item.TargetResult), item.TargetDir, item.Reason)
	}
	renderProblems(out, report.Conflicts, report.Errors)
}

func renderProblems(out io.Writer, conflicts []kitup.TargetStatus, errors []kitup.ReportError) {
	for _, item := range conflicts {
		_, _ = fmt.Fprintf(out, "conflict\t%s\t%s\t%s\n", targetHosts(item.TargetResult), item.TargetDir, item.Reason)
	}
	for _, item := range errors {
		_, _ = fmt.Fprintf(out, "error\t%s\n", item.Reason)
	}
}

func targetHosts(target kitup.TargetResult) string {
	if target.HostID != "" {
		return target.HostID
	}
	return strings.Join(target.HostIDs, ",")
}

func input(cmd *cobra.Command, opts Options) io.Reader {
	if opts.In != nil {
		return opts.In
	}
	return cmd.InOrStdin()
}

func output(cmd *cobra.Command, opts Options) io.Writer {
	if opts.Out != nil {
		return opts.Out
	}
	return cmd.OutOrStdout()
}

func errOutput(cmd *cobra.Command, opts Options) io.Writer {
	if opts.Err != nil {
		return opts.Err
	}
	return cmd.ErrOrStderr()
}
