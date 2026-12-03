package main

import (
	"os"
	"strings"
	"testing"
)

// The Claude Code and Codex copies of a skill must say the same thing.
func TestSkillCopiesMatch(t *testing.T) {
	claude, err := os.ReadFile("../../.claude/skills/vetlore-qa/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	codex, err := os.ReadFile("../../.agents/skills/vetlore-qa/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(claude) != string(codex) {
		t.Fatal(".claude/skills/vetlore-qa and .agents/skills/vetlore-qa differ; keep them identical")
	}
	agent, _ := os.ReadFile("../../.claude/agents/prd-writer.md")
	skill, _ := os.ReadFile("../../.agents/skills/prd-writer/SKILL.md")
	body := func(b []byte) string { return strings.SplitN(string(b), "---", 3)[2] }
	if body(agent) != body(skill) {
		t.Fatal(".claude/agents/prd-writer.md and .agents/skills/prd-writer/SKILL.md differ below the front matter")
	}
}
