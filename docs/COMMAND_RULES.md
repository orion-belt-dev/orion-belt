# Command rules

Command rules limit what can be run on a machine, so a grant can mean "may
restart the payments service" rather than "has a full shell". A rule applies
to one machine, or to every machine carrying a set of tags, and to everyone
who connects to it, admins included.

Rules are checked on the gateway before anything reaches the agent:

- SSH commands through the gateway (`ssh alice+web-01@gateway uptime`, `osh`,
  `ocp`)
- interactive shells, through the gateway and the console terminal
- the console file browser, which runs commands of its own

A refused command never reaches the machine, opens no session, and is written
to the audit log as `session.command.denied` with the command, the reason,
the rules that refused it and whether it came through SSH or the console.

## Allow and deny patterns

A pattern is compared with the whole command after runs of spaces are
collapsed. `*` matches any run of characters, including none.

| Pattern | Matches | Does not match |
|---|---|---|
| `systemctl restart payments` | `systemctl  restart payments` | `systemctl restart payments-worker` |
| `systemctl status *` | `systemctl status nginx` | `systemctl stop nginx` |
| `journalctl -u * --since *` | `journalctl -u app --since today` | `journalctl -u app` |

Patterns may not contain shell special characters other than `*`.

### Deny

A command matching any deny pattern is refused. Every part of a compound
command is checked, so `ls; rm -rf /srv` is refused by `rm *`, and so is
`/usr/bin/rm -rf /srv`. Commands that use command substitution (`$(...)` or
backticks) are refused on any machine with a deny pattern, since what they
run cannot be seen in advance. Interactive shells are allowed.

Deny patterns catch mistakes. They cannot stop a command that hides what it
runs, such as a script, an interpreter (`python3 -c ...`) or `sh -c`. Use an
allow list where that matters.

### Allow

When any rule for a machine has allow patterns, a command runs only if it
matches one of them, and:

- commands containing shell special characters
  (`` ; & | ` $ ( ) < > \ ' " * ? [ ] { } ~ # ! ``, tabs and newlines) are
  refused, because the agent runs every command with `sh -c` and these would
  let the shell run something other than what was matched;
- interactive shells are refused, through the gateway and in the console;
- file copies stop working on that machine: `ocp` runs `scp` and the
  console file browser runs commands of its own, and neither will match.

Deny patterns are checked first, so a command matching both is refused.

## Managing rules

Admins create, change and delete rules; operators can list them and check
commands. Each change is audited as `command_rule.create`,
`command_rule.update` or `command_rule.delete`, and applies to the next
command.

```sh
# Only these two commands on machines tagged role=payments
oadmin command-rules create --name payments --tag role=payments \
  --allow "systemctl restart payments" --allow "systemctl status *"

# No rm or shutdown on production
oadmin command-rules create --name prod-guard --tag env=prod \
  --deny "rm *" --deny "shutdown*" --deny "reboot*"

oadmin command-rules list
oadmin command-rules check pay-01 "systemctl restart payments"   # allowed
oadmin command-rules check pay-01                                # refused: interactive shell
```

The console has the same controls under **Permissions → Command rules**.

API: `GET`/`POST /api/v1/admin/command-rules`,
`PUT`/`DELETE /api/v1/admin/command-rules/{id}` and
`POST /api/v1/admin/command-rules/check`. See the
[OpenAPI document](openapi/openapi.yaml).

## What rules do not cover

Rules apply to commands. RDP, VNC and Kubernetes access go through the agent
tunnel and are not checked against them. If the rules cannot be read from
the database, commands and shells on every machine are refused until they
can.
