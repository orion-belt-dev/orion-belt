package common

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// Limits on command rules.
const (
	MaxCommandPatterns     = 50
	MaxCommandPatternBytes = 256
	MaxCommandRuleName     = 100
)

// shellMeta are the characters /bin/sh treats specially. A command run on a
// machine with an allow list may contain none of them: the agent runs every
// command through `sh -c`, so a separator, substitution, redirection, quote
// or glob would let the shell run something other than the words the
// pattern was matched against.
const shellMeta = ";&|`$()<>\\'\"*?[]{}~#!\n\r\t"

// CommandRule restricts the commands that may be run on a machine, or on
// every machine carrying a set of tags. It applies to everyone.
//
// Deny patterns refuse a command that matches any of them. Allow patterns,
// when any rule for the machine has them, refuse every command that matches
// none of them, refuse commands that contain shell metacharacters, and
// refuse interactive shells, which cannot be checked command by command.
type CommandRule struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// MachineID names one machine. Exactly one of MachineID and MachineTags
	// is set.
	MachineID string `json:"machine_id,omitempty"`
	// MachineTags selects every machine carrying all of these tags,
	// including machines added after the rule.
	MachineTags map[string]string `json:"machine_tags,omitempty"`
	// Allow and Deny are command patterns. Words are compared after runs of
	// spaces are collapsed; "*" matches any run of characters, including
	// none. "systemctl restart app" allows exactly that command and
	// "systemctl status *" allows any status query.
	Allow     []string  `json:"allow,omitempty"`
	Deny      []string  `json:"deny,omitempty"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Matches reports whether the rule applies to machine m.
func (r *CommandRule) Matches(m *Machine) bool {
	if m == nil {
		return false
	}
	if r.MachineID != "" {
		return r.MachineID == m.ID
	}
	if len(r.MachineTags) == 0 {
		return false
	}
	for k, v := range r.MachineTags {
		if got, ok := m.Tags[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// Normalize trims what an admin typed and collapses spaces in patterns.
func (r *CommandRule) Normalize() {
	r.Name = strings.TrimSpace(r.Name)
	r.MachineID = strings.TrimSpace(r.MachineID)
	r.Allow = normalizePatterns(r.Allow)
	r.Deny = normalizePatterns(r.Deny)
	if len(r.MachineTags) == 0 {
		r.MachineTags = nil
	}
}

func normalizePatterns(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range in {
		p = normalizeCommand(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// Validate rejects a rule that cannot be enforced as written.
func (r *CommandRule) Validate() error {
	if r.Name == "" || len(r.Name) > MaxCommandRuleName {
		return fmt.Errorf("name is required (at most %d characters)", MaxCommandRuleName)
	}
	if (r.MachineID == "") == (len(r.MachineTags) == 0) {
		return errors.New("set exactly one of machine_id and machine_tags")
	}
	for k, v := range r.MachineTags {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return errors.New("machine_tags keys and values must not be empty")
		}
	}
	if len(r.Allow) == 0 && len(r.Deny) == 0 {
		return errors.New("set at least one allow or deny pattern")
	}
	for _, list := range [][]string{r.Allow, r.Deny} {
		if len(list) > MaxCommandPatterns {
			return fmt.Errorf("at most %d patterns per list", MaxCommandPatterns)
		}
		for _, p := range list {
			if len(p) > MaxCommandPatternBytes {
				return fmt.Errorf("pattern %.40q is longer than %d bytes", p, MaxCommandPatternBytes)
			}
			if strings.ContainsAny(strings.ReplaceAll(p, "*", ""), shellMeta) {
				return fmt.Errorf("pattern %q: only \"*\" may be used among shell special characters", p)
			}
		}
	}
	return nil
}

// CommandDecision is the outcome of checking a command against the rules.
type CommandDecision struct {
	Allowed bool
	// Reason says why a command was refused, for the user and the audit log.
	Reason string
	// RuleIDs lists the rules that refused it.
	RuleIDs []string
}

// CheckCommand decides whether command may run on machine m. An empty
// command with interactive set is an interactive shell.
func CheckCommand(rules []*CommandRule, m *Machine, command string, interactive bool) CommandDecision {
	var applicable []*CommandRule
	var allowIDs []string
	for _, r := range rules {
		if r.Matches(m) {
			applicable = append(applicable, r)
			if len(r.Allow) > 0 {
				allowIDs = append(allowIDs, r.ID)
			}
		}
	}
	if len(applicable) == 0 {
		return CommandDecision{Allowed: true}
	}
	if interactive {
		if len(allowIDs) > 0 {
			return CommandDecision{Reason: "interactive shells are not allowed on this machine; run one of the allowed commands", RuleIDs: allowIDs}
		}
		// Deny-only rules cannot see inside an interactive shell.
		return CommandDecision{Allowed: true}
	}

	cmd := normalizeCommand(command)
	if d, denied := checkDeny(applicable, cmd); denied {
		return d
	}
	if len(allowIDs) == 0 {
		return CommandDecision{Allowed: true}
	}
	if strings.ContainsAny(command, shellMeta) {
		return CommandDecision{Reason: "shell special characters are not allowed on this machine", RuleIDs: allowIDs}
	}
	for _, r := range applicable {
		for _, p := range r.Allow {
			if globMatch(p, cmd) {
				return CommandDecision{Allowed: true}
			}
		}
	}
	return CommandDecision{Reason: "command is not on this machine's allow list", RuleIDs: allowIDs}
}

// checkDeny matches every simple command in cmd against the deny patterns.
// Command substitution hides what will run, so it is refused outright when
// any deny pattern applies.
func checkDeny(rules []*CommandRule, cmd string) (CommandDecision, bool) {
	var ids []string
	for _, r := range rules {
		if len(r.Deny) > 0 {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return CommandDecision{}, false
	}
	if strings.Contains(cmd, "`") || strings.Contains(cmd, "$(") {
		return CommandDecision{Reason: "command substitution is not allowed on this machine", RuleIDs: ids}, true
	}
	segments := strings.FieldsFunc(cmd, func(r rune) bool {
		return r == ';' || r == '&' || r == '|' || r == '\n' || r == '(' || r == ')'
	})
	for _, seg := range segments {
		seg = normalizeCommand(seg)
		if seg == "" {
			continue
		}
		candidates := []string{seg}
		// "/usr/bin/rm -rf x" is denied by "rm *" too.
		if first, rest, _ := strings.Cut(seg, " "); strings.Contains(first, "/") {
			candidates = append(candidates, strings.TrimSpace(path.Base(first)+" "+rest))
		}
		for _, r := range rules {
			for _, p := range r.Deny {
				for _, c := range candidates {
					if globMatch(p, c) {
						return CommandDecision{Reason: fmt.Sprintf("command matches the deny pattern %q", p), RuleIDs: []string{r.ID}}, true
					}
				}
			}
		}
	}
	return CommandDecision{}, false
}

// ActionCommandDenied is the audit action for a command or shell refused by
// the command rules.
const ActionCommandDenied = "session.command.denied"

// maxAuditedCommand bounds the command text kept in a denial's audit entry.
const maxAuditedCommand = 1024

// CommandRuleLister is the store call CheckCommandRules needs.
type CommandRuleLister interface {
	ListCommandRules(ctx context.Context) ([]*CommandRule, error)
}

// CheckCommandRules reads the rules and checks command against them. When
// the rules cannot be read the command is refused: they are an access
// control, and running a command they might forbid is worse than a retry.
func CheckCommandRules(ctx context.Context, store CommandRuleLister, m *Machine, command string, interactive bool) CommandDecision {
	rules, err := store.ListCommandRules(ctx)
	if err != nil {
		return CommandDecision{Reason: "the command rules could not be read; try again"}
	}
	return CheckCommand(rules, m, command, interactive)
}

// AgentControlPrefix starts the commands the gateway sends agents to manage
// them (orion:status, orion:update, ...). They are not shell commands, and no
// user session may carry one.
const AgentControlPrefix = "orion:"

// IsAgentControlCommand reports whether a command is, or could be read as, an
// agent control command.
func IsAgentControlCommand(command string) bool {
	return strings.HasPrefix(strings.TrimSpace(command), AgentControlPrefix)
}

// NewCommandDeniedAudit is the audit entry for a refused command. source is
// "ssh" for the gateway and "web" for the console.
func NewCommandDeniedAudit(userID string, m *Machine, remoteUser, command, source, ip string, d CommandDecision) *AuditLog {
	if len(command) > maxAuditedCommand {
		command = command[:maxAuditedCommand]
	}
	ruleIDs := d.RuleIDs
	if ruleIDs == nil {
		ruleIDs = []string{}
	}
	return NewAuditLog(userID, ActionCommandDenied, "machine:"+m.ID, ip, map[string]interface{}{
		"machine":     m.Name,
		"remote_user": remoteUser,
		"command":     command,
		"interactive": command == "",
		"source":      source,
		"reason":      d.Reason,
		"rule_ids":    ruleIDs,
	})
}

// normalizeCommand collapses runs of whitespace to single spaces.
func normalizeCommand(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// globMatch reports whether s matches pattern, where "*" matches any run of
// characters and everything else matches itself.
func globMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, last)
}
