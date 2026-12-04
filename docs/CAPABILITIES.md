# Capability definitions

A capability definition gives a name people understand, such as "restart
payment service" or "read production logs", to the machines, logins and
commands it stands for. Admins and operators manage them under
**Capabilities** in the console, with `oadmin capabilities`, or through
`/api/v1/capability-definitions`. Any signed-in user can read them.

This is separate from the access catalog (`GET /api/v1/capabilities`, the
console's **Access catalog**). The catalog is derived from each user's own
grants, requests and sessions. Definitions are curated by admins.

## What a definition holds

```json
{
  "name": "Restart payment service",
  "description": "Restart the payments daemon after a config push",
  "targets": [
    {
      "machine_tags": {"app": "payments"},
      "access_type": "ssh",
      "remote_users": ["deploy"],
      "commands": ["sudo systemctl restart payments"]
    },
    {"machine_id": "4b1d…", "access_type": "rdp"}
  ],
  "relationships": ["grant", "tag"]
}
```

| Field | Meaning |
|-------|---------|
| `name` | Up to 128 characters. Unique among live definitions, ignoring case. |
| `description` | Optional, up to 2000 characters. |
| `targets` | 1 to 50. Each has either `machine_id` (one machine, which must exist) or `machine_tags` (every machine carrying all the tags). |
| `targets[].access_type` | `ssh`, `scp`, `both`, `rdp`, `vnc` or `k8s`. |
| `targets[].remote_users` | Logins, checked the way grants are: required for `ssh`/`scp`/`both`, empty for `rdp`/`vnc`, `namespace/role` scopes for `k8s`. |
| `targets[].commands` | What the capability is for. **Recorded, not enforced**: a session opened under it is not limited to these commands. |
| `relationships` | Who the capability is offered to: users related to a target machine through a `grant`, a past `request`, a past `session`, a machine sharing a `tag`, or the whole `directory`. Empty offers it to everyone. |

## Versions

Every saved edit stores a new, immutable version, numbered from 1. An edit
must name the version it starts from (`"version": 3`). If someone else saved
in the meantime, the edit is refused with `409` and nothing is overwritten.
Saving without changes adds no version.

Definitions are archived rather than deleted. An archived definition drops out
of the default list (`?archived=true` includes it), can't be edited, and frees
its name for reuse. All of its versions stay readable through
`GET /api/v1/capability-definitions/{id}/versions/{n}`. Anything that stores a
`(definition id, version)` pair can always resolve exactly what it referred to.

Creates, edits and archives are audited as `capability.create`,
`capability.update` and `capability.archive`, with the definition's ID, name
and version.

## Command line

```sh
oadmin capabilities list [--archived]
oadmin capabilities show <id> [version]
oadmin capabilities history <id>
oadmin capabilities create --file def.json
oadmin capabilities show <id> --json > def.json   # edit, keep "version"
oadmin capabilities update <id> --file def.json
oadmin capabilities archive <id>
```

## What definitions don't do

A definition grants nothing by itself, and access requests don't reference
definitions. Requesting access by capability is
[#56](https://github.com/orion-belt-dev/orion-belt/issues/56), and it resolves
requests against these definitions and versions.
