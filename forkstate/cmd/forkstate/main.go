package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/Movineo/forkstate/internal/branch"
	"github.com/Movineo/forkstate/internal/engine"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}

	switch args[0] {
	case "version":
		fmt.Println("forkstate v0.1.0")
		return nil

	case "init":
		if len(args) != 2 {
			return fmt.Errorf("usage: forkstate init <project>")
		}
		return initProject(args[1])

	case "event":
		if len(args) != 7 || args[1] != "append" {
			return fmt.Errorf("usage: forkstate event append <project> <branch> <type> <key> <value>")
		}
		return appendEvent(args[2], args[3], args[4], args[5], args[6])

	case "branch":
		if len(args) < 2 {
			return fmt.Errorf("usage: forkstate branch <create|fork|list|show|promote|archive|delete> ...")
		}

		switch args[1] {
		case "create":
			if len(args) != 4 {
				return fmt.Errorf("usage: forkstate branch create <project> <name>")
			}
			return createBranch(args[2], args[3])

		case "fork":
			if len(args) == 5 {
				return forkBranch(args[2], args[3], args[4])
			}
			if len(args) == 7 && args[5] == "--at" {
				sequence, err := strconv.ParseUint(args[6], 10, 64)
				if err != nil {
					return fmt.Errorf("invalid fork sequence %q: expected a non-negative integer", args[6])
				}
				return forkBranchAt(args[2], args[3], args[4], &sequence)
			}
			return fmt.Errorf("usage: forkstate branch fork <project> <source-branch> <new-branch> [--at <sequence>]")
		case "promote":
			if len(args) != 5 {
				return fmt.Errorf("usage: forkstate branch promote <project> <parent-branch> <child-branch>")
			}
			return promoteBranch(args[2], args[3], args[4])

		case "archive":
			if len(args) != 4 {
				return fmt.Errorf("usage: forkstate branch archive <project> <branch>")
			}
			return archiveBranch(args[2], args[3])

		case "delete":
			if len(args) != 4 {
				return fmt.Errorf("usage: forkstate branch delete <project> <branch>")
			}
			return deleteBranch(args[2], args[3])

		case "export":
			if len(args) != 5 {
				return fmt.Errorf("usage: forkstate branch export <project> <branch> <archive>")
			}
			return exportBranch(args[2], args[3], args[4])

		case "import":
			if len(args) != 4 && len(args) != 5 {
				return fmt.Errorf("usage: forkstate branch import <project> <archive> [name]")
			}
			name := ""
			if len(args) == 5 {
				name = args[4]
			}
			return importBranch(args[2], args[3], name)

		case "list":
			if len(args) != 3 {
				return fmt.Errorf("usage: forkstate branch list <project>")
			}
			return listBranches(args[2])

		case "show":
			if len(args) != 4 {
				return fmt.Errorf("usage: forkstate branch show <project> <branch>")
			}
			return showBranch(args[2], args[3])

		default:
			return fmt.Errorf("unknown branch command: %s", args[1])
		}

	case "log":
		if len(args) != 3 {
			return fmt.Errorf("usage: forkstate log <project> <branch>")
		}
		return showLog(args[1], args[2])

	case "state":
		if len(args) != 3 {
			return fmt.Errorf("usage: forkstate state <project> <branch>")
		}
		return showState(args[1], args[2])

	case "compare":
		if len(args) != 4 {
			return fmt.Errorf("usage: forkstate compare <project> <branch-a> <branch-b>")
		}
		return compareBranches(args[1], args[2], args[3])

	case "history":
		if len(args) == 4 && args[1] == "hash" {
			return historyHash(args[2], args[3])
		}
		if len(args) == 4 && args[1] == "verify" {
			return verifyPersistedHistory(args[2], args[3])
		}
		if len(args) == 5 && args[1] == "verify" {
			return verifyHistory(args[2], args[3], args[4])
		}
		return fmt.Errorf("usage: forkstate history hash <project> <branch> | history verify <project> <branch> [hash]")

	case "help", "--help", "-h":
		printUsage()
		return nil

	default:
		return fmt.Errorf("unknown command: %s", args[0])
	}
}

func branchRoot(project string) string {
	return filepath.Join(project, ".forkstate", "branches")
}

func initProject(project string) error {
	if err := os.MkdirAll(project, 0755); err != nil {
		return err
	}

	mainBranch, err := branch.Create(
		branchRoot(project),
		"main",
		"",
		0,
		engine.State{},
	)
	if err != nil {
		return fmt.Errorf("initialise project: %w", err)
	}
	defer mainBranch.Close()

	fmt.Printf("Initialised FORKSTATE project: %s\n", project)
	fmt.Println("Created branch: main")

	return nil
}

func appendEvent(project, branchName, eventType, key, rawValue string) error {
	value, err := strconv.ParseInt(rawValue, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid integer value %q", rawValue)
	}

	targetBranch, err := branch.Open(branchRoot(project), branchName)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", branchName, err)
	}
	defer targetBranch.Close()

	event := engine.Event{
		Type:  eventType,
		Key:   key,
		Value: value,
	}

	if err := targetBranch.Append(event); err != nil {
		return fmt.Errorf("append event: %w", err)
	}

	fmt.Printf("Event appended to %s (sequence %d)\n", branchName, len(targetBranch.Events()))
	return nil
}

func createBranch(project, name string) error {
	return forkBranch(project, "main", name)
}

func forkBranch(project, sourceName, newName string) error {
	return forkBranchAt(project, sourceName, newName, nil)
}

func forkBranchAt(project, sourceName, newName string, requestedSequence *uint64) error {
	root := branchRoot(project)

	source, err := branch.Open(root, sourceName)
	if err != nil {
		return fmt.Errorf("open source branch %q: %w", sourceName, err)
	}
	defer source.Close()

	var state engine.State
	var forkSequence uint64

	if requestedSequence == nil {
		state, forkSequence, err = source.Snapshot()
	} else {
		forkSequence = *requestedSequence
		state, err = source.SnapshotAt(forkSequence)
	}
	if err != nil {
		return fmt.Errorf("snapshot source branch %q: %w", sourceName, err)
	}

	newBranch, err := branch.Create(
		root,
		newName,
		sourceName,
		forkSequence,
		state,
	)
	if err != nil {
		return fmt.Errorf("create branch: %w", err)
	}
	defer newBranch.Close()

	fmt.Printf("Created branch: %s\n", newName)
	fmt.Printf("Parent: %s\n", sourceName)
	fmt.Printf("Fork sequence: %d\n", forkSequence)

	return nil
}

func promoteBranch(project, parentName, childName string) error {
	root := branchRoot(project)

	parent, err := branch.Open(root, parentName)
	if err != nil {
		return fmt.Errorf("open parent branch %q: %w", parentName, err)
	}
	defer parent.Close()

	child, err := branch.Open(root, childName)
	if err != nil {
		return fmt.Errorf("open child branch %q: %w", childName, err)
	}
	defer child.Close()

	if err := branch.Promote(parent, child); err != nil {
		return fmt.Errorf("promote branch %q into %q: %w", childName, parentName, err)
	}

	fmt.Printf("Promoted branch %s into %s\n", childName, parentName)
	return nil
}

func archiveBranch(project, name string) error {
	if err := branch.Archive(branchRoot(project), name); err != nil {
		return fmt.Errorf("archive branch %q: %w", name, err)
	}
	fmt.Printf("Archived branch: %s\n", name)
	return nil
}

func deleteBranch(project, name string) error {
	if err := branch.Delete(branchRoot(project), name); err != nil {
		return fmt.Errorf("delete branch %q: %w", name, err)
	}
	fmt.Printf("Deleted branch: %s\n", name)
	return nil
}

func exportBranch(project, name, archive string) error {
	if err := branch.Export(branchRoot(project), name, archive); err != nil {
		return fmt.Errorf("export branch %q: %w", name, err)
	}
	fmt.Printf("Exported branch %s to %s\n", name, archive)
	return nil
}

func importBranch(project, archive, name string) error {
	imported, err := branch.Import(branchRoot(project), archive, name)
	if err != nil {
		return fmt.Errorf("import branch: %w", err)
	}
	defer imported.Close()
	fmt.Printf("Imported branch: %s\n", imported.Metadata().Name)
	return nil
}

func compareBranches(project, firstName, secondName string) error {
	root := branchRoot(project)

	first, err := branch.Open(root, firstName)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", firstName, err)
	}
	defer first.Close()

	second, err := branch.Open(root, secondName)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", secondName, err)
	}
	defer second.Close()

	result, err := branch.Compare(first, second)
	if err != nil {
		return err
	}

	fmt.Printf("\nComparing %s and %s\n", result.FirstBranch, result.SecondBranch)
	fmt.Println("----------------------------------------")
	fmt.Printf("%s hash: %s\n", result.FirstBranch, result.FirstHash)
	fmt.Printf("%s hash: %s\n", result.SecondBranch, result.SecondHash)

	if result.Equal {
		fmt.Println("\nStates are identical.")
		return nil
	}

	fmt.Printf("\n%d difference(s):\n", len(result.Changes))

	for _, change := range result.Changes {
		switch change.Kind {
		case "added":
			fmt.Printf("  + %s: %d\n", change.Key, change.After)

		case "removed":
			fmt.Printf("  - %s: %d\n", change.Key, change.Before)

		case "changed":
			fmt.Printf(
				"  ~ %s: %d -> %d\n",
				change.Key,
				change.Before,
				change.After,
			)
		}
	}

	return nil
}

func listBranches(project string) error {
	entries, err := os.ReadDir(branchRoot(project))
	if err != nil {
		return fmt.Errorf("read branches: %w", err)
	}

	fmt.Printf("Branches in %s\n", project)
	fmt.Println("----------------------------------------")

	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name()[0] == '.' {
			continue
		}

		b, err := branch.Open(branchRoot(project), entry.Name())
		if err != nil {
			return fmt.Errorf("open branch %q: %w", entry.Name(), err)
		}

		meta := b.Metadata()
		eventCount := len(b.Events())
		if err := b.Close(); err != nil {
			return fmt.Errorf("close branch %q: %w", entry.Name(), err)
		}

		fmt.Printf("%-20s parent: %-15s fork: %-6d events: %d\n",
			meta.Name, displayParent(meta.Parent), meta.ForkSequence, eventCount)
		count++
	}

	if count == 0 {
		fmt.Println("No branches found.")
	}
	return nil
}

func displayParent(parent string) string {
	if parent == "" {
		return "-"
	}
	return parent
}

func showBranch(project, name string) error {
	b, err := branch.Open(branchRoot(project), name)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", name, err)
	}
	defer b.Close()

	meta := b.Metadata()
	state, err := b.State()
	if err != nil {
		return fmt.Errorf("read branch state: %w", err)
	}

	fmt.Printf("Branch:        %s\n", meta.Name)
	fmt.Printf("Parent:        %s\n", displayParent(meta.Parent))
	fmt.Printf("Fork sequence: %d\n", meta.ForkSequence)
	fmt.Printf("Events:        %d\n", len(b.Events()))
	fmt.Printf("State hash:    %s\n", engine.Hash(state))

	return nil
}

func showLog(project, name string) error {
	b, err := branch.Open(branchRoot(project), name)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", name, err)
	}

	defer b.Close()

	events := b.Events()
	fmt.Printf("Event history: %s\n", name)
	fmt.Println("----------------------------------------")

	if len(events) == 0 {
		fmt.Println("No events recorded.")
		return nil
	}

	for _, event := range events {
		fmt.Printf("#%-4d %-8s key=%-16s value=%d\n",
			event.Sequence, event.Type, event.Key, event.Value)
	}
	return nil
}

func historyHash(project, name string) error {
	b, err := branch.Open(branchRoot(project), name)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", name, err)
	}
	defer b.Close()

	events, err := b.ReadEvents()
	if err != nil {
		return fmt.Errorf("read branch history: %w", err)
	}
	historyHash, err := engine.HistoryHash(events)
	if err != nil {
		return fmt.Errorf("hash branch history: %w", err)
	}
	fmt.Println(historyHash)
	return nil
}

func verifyHistory(project, name, expected string) error {
	b, err := branch.Open(branchRoot(project), name)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", name, err)
	}
	defer b.Close()

	events, err := b.ReadEvents()
	if err != nil {
		return fmt.Errorf("read branch history: %w", err)
	}
	if err := engine.VerifyHistory(events, expected); err != nil {
		return fmt.Errorf("verify branch history: %w", err)
	}
	fmt.Printf("History verified: %s\n", name)
	return nil
}

func verifyPersistedHistory(project, name string) error {
	b, err := branch.Open(branchRoot(project), name)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", name, err)
	}
	defer b.Close()
	if err := b.VerifyHistory(); err != nil {
		return fmt.Errorf("verify persisted branch history: %w", err)
	}
	fmt.Printf("Persisted history verified: %s\n", name)
	return nil
}

func showState(project, name string) error {
	b, err := branch.Open(branchRoot(project), name)
	if err != nil {
		return fmt.Errorf("open branch %q: %w", name, err)
	}
	defer b.Close()

	state, err := b.State()
	if err != nil {
		return fmt.Errorf("read branch state: %w", err)
	}

	fmt.Printf("Current state: %s\n", name)
	fmt.Println("----------------------------------------")

	if len(state) == 0 {
		fmt.Println("(empty)")
		return nil
	}

	keys := make([]string, 0, len(state))
	for key := range state {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		fmt.Printf("%-20s %d\n", key, state[key])
	}
	return nil
}

func printUsage() {
	fmt.Println("FORKSTATE — Branchable Execution Runtime")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  forkstate init <project>")
	fmt.Println("  forkstate event append <project> <branch> <type> <key> <value>")
	fmt.Println("  forkstate branch create <project> <name>")
	fmt.Println("  forkstate branch fork <project> <source-branch> <new-branch>")
	fmt.Println("  forkstate branch fork <project> <source-branch> <new-branch> --at <sequence>")
	fmt.Println("  forkstate branch list <project>")
	fmt.Println("  forkstate branch show <project> <branch>")
	fmt.Println("  forkstate branch promote <project> <parent-branch> <child-branch>")
	fmt.Println("  forkstate branch archive <project> <branch>")
	fmt.Println("  forkstate branch delete <project> <branch>")
	fmt.Println("  forkstate branch export <project> <branch> <archive>")
	fmt.Println("  forkstate branch import <project> <archive> [name]")
	fmt.Println("  forkstate log <project> <branch>")
	fmt.Println("  forkstate state <project> <branch>")
	fmt.Println("  forkstate compare <project> <branch-a> <branch-b>")
	fmt.Println("  forkstate history hash <project> <branch>")
	fmt.Println("  forkstate history verify <project> <branch> <hash>")
	fmt.Println("  forkstate version")
}
