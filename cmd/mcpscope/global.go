package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

func globalSwitch(path, server string, enabled bool, vendors string, dry, replace bool, plan string, asJSON bool) error {
	agents, err := agentsOf(vendors)
	if err != nil {
		return err
	}
	if replace && !dry && plan == "" {
		return usagef("preview --global --replace --dry-run first, then pass the reviewed --plan-sha")
	}
	if err := checkOldHome(path); err != nil {
		return err
	}
	state := manifest.DefaultStateDir()
	// A running older service could keep writing the very project entries
	// that Global removes. An offline service is fine, just as for a repo.
	if client, err := serviceOf(path, state); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if info, err := client.Info(ctx); err == nil && !info.SupportsGlobal {
			return errors.New("the running MCPScope service does not support Global. Restart it with this version before changing Global")
		}
	}
	rep, err := migrate.SwitchGlobal(migrate.GlobalOptions{
		ManifestPath: path, StateDir: state, Server: server, Enabled: enabled, Agents: agents,
		DryRun: dry, Replace: replace, PlanSHA256: plan,
	})
	if errors.Is(err, migrate.ErrPlanChanged) {
		return fmt.Errorf("settings changed after the preview. Review Global again before changing %s", server)
	}
	if err != nil {
		return err
	}
	if !dry && rep.BackupID != "" && tellServiceAfter(path, state, rep.BackupID) {
		rep.Notes = append(rep.Notes, "The service has not confirmed the change yet. Check its status.")
	}
	if asJSON {
		return printJSON(rep)
	}
	stateWord := "off"
	if enabled {
		stateWord = "on"
	}
	if dry {
		fmt.Printf("Preview of Global %s for %s. Nothing changed.\n", stateWord, server)
	} else {
		fmt.Printf("Global is %s for %s.\n", stateWord, server)
	}
	fmt.Println("  agents: " + strings.Join(rep.Agents, ", "))
	for _, file := range rep.Files {
		fmt.Printf("  %s in %s: %s\n", file.Action, file.Agent, file.Path)
	}
	for _, problem := range rep.Blocked {
		fmt.Printf("  blocked in %s: %s. %s\n", problem.Agent, problem.Path, problem.Reason)
	}
	if len(rep.ProjectOn) > 0 {
		fmt.Println("  on after Global turns off: " + strings.Join(rep.ProjectOn, ", "))
	}
	if len(rep.ProjectOff) > 0 {
		fmt.Println("  off after Global turns off: " + strings.Join(rep.ProjectOff, ", "))
	}
	if len(rep.ProjectUnlisted) > 0 {
		fmt.Println("  no project entry after Global turns off: " + strings.Join(rep.ProjectUnlisted, ", "))
	}
	for _, note := range rep.Notes {
		fmt.Println("  " + note)
	}
	if dry {
		fmt.Println("  plan: " + rep.PlanSHA256)
		if len(rep.Blocked) > 0 {
			fmt.Println("Resolve the blocked files or select different agents before applying.")
		}
	} else if rep.BackupID != "" {
		fmt.Println("  undo: mcpscope restore " + rep.BackupID)
	}
	return nil
}
