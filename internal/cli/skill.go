package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TTWShell/zodiac-core/skills"
)

const defaultSkillName = "zodiac-check"

func newSkillCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Manage bundled ZodiacCore Agent Skills",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return cmd.Help()
		},
	}
	cmd.AddCommand(newSkillListCommand(), newSkillExportCommand())
	return cmd
}

func newSkillListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List bundled ZodiacCore Agent Skills",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			names, err := bundledSkills()
			if err != nil {
				return err
			}
			for _, name := range names {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), name); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func newSkillExportCommand() *cobra.Command {
	var output string
	var force bool
	cmd := &cobra.Command{
		Use:   "export [name]",
		Short: "Export a bundled Agent Skill (defaults to " + defaultSkillName + ")",
		Example: "  zodiac skill export --output ~/.claude/skills\n" +
			"  zodiac skill export zodiac-docs --output ~/.agents/skills\n" +
			"  zodiac skill export zodiac-check --output ~/.gemini/skills --force",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := defaultSkillName
			if len(args) == 1 {
				name = args[0]
			}
			target, err := exportSkill(name, output, force)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(),
				"Exported skill %q to %s\n\nThe skill follows your project's ZodiacCore version. Re-export when the entry SKILL.md changes.\n",
				name, target)
			return err
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "Parent skills directory (writes to <output>/<name>; required)")
	cmd.Flags().BoolVar(&force, "force", false, "Replace an existing skill directory")
	if err := cmd.MarkFlagRequired("output"); err != nil {
		panic(err)
	}
	return cmd
}

func bundledSkills() ([]string, error) {
	entries, err := fs.ReadDir(skills.Files, ".")
	if err != nil {
		return nil, fmt.Errorf("read bundled skills: %w", err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

type skillEntry struct {
	rel   string
	isDir bool
	data  []byte
}

func exportSkill(name, outputDir string, force bool) (string, error) {
	names, err := bundledSkills()
	if err != nil {
		return "", err
	}
	if !slices.Contains(names, name) {
		return "", fmt.Errorf("unknown skill %q (available: %s)", name, strings.Join(names, ", "))
	}
	if strings.TrimSpace(outputDir) == "" {
		return "", errors.New("output directory is required")
	}
	absOut, err := filepath.Abs(outputDir)
	if err != nil {
		return "", fmt.Errorf("resolve output directory: %w", err)
	}

	entries, err := collectSkillEntries(name)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(absOut, 0o755); err != nil {
		return "", fmt.Errorf("create output directory: %w", err)
	}

	target := filepath.Join(absOut, name)
	info, err := os.Lstat(target)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("destination %q must be a directory, not a file or symbolic link", target)
		}
		if !force {
			contents, readErr := os.ReadDir(target)
			if readErr != nil {
				return "", fmt.Errorf("read destination directory: %w", readErr)
			}
			if len(contents) != 0 {
				return "", fmt.Errorf("destination %q already exists and is not empty; pass --force to replace", target)
			}
			if err := writeSkillEntries(target, entries); err != nil {
				return "", err
			}
			return target, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("inspect destination: %w", err)
	}

	tmpDir, err := os.MkdirTemp(absOut, "."+name+".tmp-*")
	if err != nil {
		return "", fmt.Errorf("create staging directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if err := writeSkillEntries(tmpDir, entries); err != nil {
		return "", err
	}
	if force {
		if err := os.RemoveAll(target); err != nil {
			return "", fmt.Errorf("remove existing destination: %w", err)
		}
	}
	if err := os.Rename(tmpDir, target); err != nil {
		return "", fmt.Errorf("install skill directory: %w", err)
	}
	return target, nil
}

func collectSkillEntries(name string) ([]skillEntry, error) {
	var entries []skillEntry
	err := fs.WalkDir(skills.Files, name, func(path string, item fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == name {
			return nil
		}
		rel := strings.TrimPrefix(path, name+"/")
		if item.IsDir() {
			entries = append(entries, skillEntry{rel: rel, isDir: true})
			return nil
		}
		data, err := skills.Files.ReadFile(path)
		if err != nil {
			return err
		}
		entries = append(entries, skillEntry{rel: rel, data: data})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read skill %q: %w", name, err)
	}
	return entries, nil
}

func writeSkillEntries(dir string, entries []skillEntry) error {
	for _, item := range entries {
		path := filepath.Join(dir, filepath.FromSlash(item.rel))
		if item.isDir {
			if err := os.Mkdir(path, 0o755); err != nil {
				return fmt.Errorf("create directory %s: %w", item.rel, err)
			}
			continue
		}
		if err := os.WriteFile(path, item.data, 0o644); err != nil {
			return fmt.Errorf("write file %s: %w", item.rel, err)
		}
	}
	return nil
}
