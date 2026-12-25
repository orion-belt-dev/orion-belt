# Changelog

All notable changes to `orion-belt-sdk` are recorded here. The SDK tracks the
Orion Belt server API; see the server release notes for API-level detail.

## 1.4.0

- Add the optional `admin_state` field to `Machine` and `UpdateMachineRequest`,
  for the machine admin state (active, paused, revoked, archived) that Orion
  Belt server 1.8.2 introduced separately from live connectivity.

No breaking changes: the field is optional, and code written against 1.3.0
keeps working.

## 1.3.0 and earlier

Released without a changelog file. See the Git history and the PyPI release
pages for those versions.
