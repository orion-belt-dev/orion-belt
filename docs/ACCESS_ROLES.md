# Access roles

An access role is a named set of machine grants, such as "dba: SSH as
`postgres` on every machine tagged `role=db`". Assigning the role to a user
gives them those grants. Taking it away, or removing a grant from the role,
revokes them.

Access roles are separate from the account role (admin, operator, auditor,
user), which decides what someone may do in Orion Belt itself. An access role
only gives machine access.

## How a role becomes access

A role does not add a second way to check access. Each grant in a role is
resolved to ordinary permissions, one per machine it covers, and the gateway,
the console and OpenFGA check those as they check any other grant. The
permissions record which role created them, so:

- Editing a role applies at once to everyone who holds it: grants for
  machines outside the role are revoked, new ones are created, and
  changed remote users are updated.
- A grant selected by tags covers machines added or retagged later, as soon
  as the machine is saved or its agent registers.
- When a user holds two roles that cover the same machine and access type,
  they get one grant with the remote users of both. The grant stays while
  either role still covers it.
- Grants an admin made by hand, and grants from a single sign-on group
  mapping, are never changed or taken over by a role. If such a grant already
  exists on a machine, the role adds nothing there. When the other grant is
  revoked, the role's grant takes its place.
- Revoking a grant a role created takes effect, and the role does not put it
  back until the role itself is changed. To remove access for good, change
  the role or the assignment.

## Managing roles

Only admins can create, change, assign or delete roles. Operators can list
them. A role is written as JSON with the same grant shape as a group mapping:

```bash
oadmin access-roles create --file - <<'JSON'
{
  "name": "dba",
  "description": "Database administrators",
  "grants": [
    {"machine_tags": {"role": "db"}, "access_type": "ssh", "remote_users": ["postgres"]}
  ]
}
JSON

oadmin access-roles list
oadmin access-roles assign <role-id> alice
oadmin access-roles unassign <role-id> alice
oadmin access-roles show <role-id> --json > dba.json   # edit, then:
oadmin access-roles update <role-id> --file dba.json
oadmin access-roles delete <role-id>
```

The console has the same controls under **Permissions → Access roles**.

Deleting a role revokes the grants it gave before the role is removed. A
role that a single sign-on group mapping still assigns cannot be deleted:
change or delete the mapping first.

## Roles from single sign-on groups

A group mapping can assign a role instead of, or as well as, a single grant:

```bash
oadmin idp-mappings create --group prod-dba --access-role <role-id>
```

Members of the group get the role at each sign-in through the provider, and
lose it at the first sign-in where the group does not list them. A role given by a group is shown
with the source `idp`. It cannot be unassigned by hand while the group still
lists the user. See [SETUP.md](SETUP.md#mapping-groups-to-roles-and-grants).

## Audit

| Action | When |
|---|---|
| `access_role.create`, `access_role.update`, `access_role.delete` | A role is changed. Updates record the role before and after. |
| `access_role.member.add`, `access_role.member.remove` | A role is assigned or unassigned directly. |
| `idp.access_role.add`, `idp.access_role.remove` | A group mapping gives or takes away a role at sign-in. |
| `access_role.grant.add`, `access_role.grant.update`, `access_role.grant.revoke` | A role creates, changes or revokes a user's grant on one machine. The entry names the roles behind the grant and what triggered the change. |
