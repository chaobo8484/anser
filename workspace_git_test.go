package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceGitInfo(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "plain.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}

	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	svc := NewWorkspaceService(chat, crew)

	if err := svc.Open(root); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if info := svc.GitInfo(); info.IsGit || info.Branch != "" || info.Dirty {
		t.Fatalf("non-git workspace info = %+v", info)
	}

	setupRepo(t, root)
	info := svc.GitInfo()
	if !info.IsGit {
		t.Fatal("git workspace should be detected")
	}
	if info.Branch == "" || info.Detached {
		t.Fatalf("branch info = %+v", info)
	}
	if info.Dirty || info.ChangedFiles != 0 {
		t.Fatalf("clean repo info = %+v", info)
	}

	if err := os.WriteFile(filepath.Join(root, "new-file.txt"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	info = svc.GitInfo()
	if !info.Dirty || info.ChangedFiles != 1 {
		t.Fatalf("dirty repo info = %+v", info)
	}
}

func TestWorkspaceGitBranchesAndCheckout(t *testing.T) {
	root := t.TempDir()
	setupRepo(t, root)
	mustGit(t, root, "branch", "feature")

	chat := NewChatService()
	defer chat.Close()
	crew := NewCrewService()
	svc := NewWorkspaceService(chat, crew)
	if err := svc.Open(root); err != nil {
		t.Fatalf("Open: %v", err)
	}

	branches := svc.GitBranches()
	if len(branches) != 2 {
		t.Fatalf("branches = %+v, want 2", branches)
	}
	featureFound := false
	currentCount := 0
	for _, b := range branches {
		if b.Name == "feature" {
			featureFound = true
		}
		if b.Current {
			currentCount++
		}
	}
	if !featureFound || currentCount != 1 {
		t.Fatalf("branches = %+v, want feature plus one current", branches)
	}

	if err := svc.CheckoutGitBranch("--orphan"); err == nil {
		t.Fatal("option-like branch name should be rejected")
	}
	if err := svc.CheckoutGitBranch("feature"); err != nil {
		t.Fatalf("CheckoutGitBranch: %v", err)
	}
	if info := svc.GitInfo(); info.Branch != "feature" {
		t.Fatalf("branch after checkout = %q, want feature", info.Branch)
	}
}
