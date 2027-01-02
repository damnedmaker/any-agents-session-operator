package session

import "testing"

func TestLabelLeavesOutACommandLine(t *testing.T) {
	const command = "deploy --pass placeholder --wait"
	for description, want := range map[string]string{
		"Deploy the thing":            "shell Deploy the thing",
		command:                       "shell",
		"deploy --pass place":         "shell",
		"deploy --pass… [+9 chars]":   "shell",
		command + " and more of it":   "shell",
		"Wait… then deploy the thing": "shell Wait… then deploy the thing",
	} {
		if got := label("shell", description, command); got != want {
			t.Errorf("label(%q) = %q, want %q", description, got, want)
		}
	}
	if got := label("shell", "deploy --pass placeholder --wait", "deploy --pass… [+20 chars]"); got != "shell" {
		t.Errorf("clipped command: %q", got)
	}
	if got := label("subagent", "Review the diff", ""); got != "subagent Review the diff" {
		t.Errorf("no command: %q", got)
	}
}
