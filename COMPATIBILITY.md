# Compatibility and deprecation policy

This policy applies from version 1.0.0. Before that, a minor release could change the API (see the upgrade guide at https://gopcorn.github.io/upgrade/).

## Versions

Each module has its own version (`sdk`, `kernel`, `client`, `adapters`, `proto`, `conformance` and `cmd/kernelctl`). Each follows semantic versioning:

- A **patch** release fixes a bug. It does not change an exported API or a proto field.
- A **minor** release adds. It can add functions, types, methods, fields and proto fields. It does not remove or change anything that exists.
- A **major** release can remove or change. The old major version gets fixes for security problems for 12 months.

## What counts as the API

- Every exported name in `sdk`, `client` and `kernel`.
- The proto messages and services in `proto`. A field number is never reused. A field is never removed in a minor release.
- The environment variables, flags and exit behaviour of the `kernel` binary, and the commands of `kernelctl`.
- The format of the sign-in config, the policy file, the tokens file and the keys file.

## How CI checks it

For each pull request, CI runs these checks against the newest released version:

- `apidiff` on `sdk`, `client` and `kernel` (`scripts/apicheck.sh`).
- `buf breaking` on `proto`.
- `scripts/compat.sh`: a small features process runs against the kernel of the pull request and the newest released kernel, with the client of the pull request and the newest released client. A combination that must not work is listed in `scripts/compat/known.txt`.

A change that breaks something on purpose carries the label `breaking`. From 1.0.0, such a change is only for a major release.

## Which versions work together

| Kernel | Client | Result |
| --- | --- | --- |
| The same minor version | The same minor version | Works |
| A newer minor version | An older minor version | Works from 1.0.0. Before that, see `scripts/compat/known.txt` |
| An older minor version | A newer minor version | Works, but a feature of the client that needs a newer kernel is refused at startup with a message that says so |

The table of the combinations that CI tested is in the summary of the `compat` job.

Newer capabilities need the newer side on both ends:

| Capability | Needs |
| --- | --- |
| Runners in the kernel's process | `sdk`, `kernel` |
| Runners in a features process | `sdk`, `client`; the state shows in the kernel only with a kernel that has `ReportRunners` (an older kernel answers Unimplemented, and the client stops reporting and logs it) |
| Workflows | `sdk`, `kernel`, `adapters` (Temporal); a features process also `client` and `proto`. A kernel that does not list `workflows` in the hello reply is treated as having no engine |
| Features that read their own config (`Host.Config`) | `sdk`, `kernel`, `client` |

## Deprecation

- A function, type, setting or command is marked deprecated in a minor release. The comment and the release notes say what to use in its place, and since which version.
- A deprecated name works for at least two minor releases and 6 months, whichever is longer.
- The kernel logs a warning at startup when it uses a deprecated setting.
- A deprecated name is removed only in a major release.
