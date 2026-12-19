# Security policy

## Report a vulnerability

Do not open a public issue for a security problem. Use the **Security** tab of this
repository on GitHub ("Report a vulnerability") to tell the maintainers in private. Say
which module and version is affected, how to reproduce the problem, and what an attacker
gains. You get an answer from a maintainer, and a fix and an advisory when the report is
confirmed.

## Which versions get fixes

Each module (`sdk`, `kernel`, `client`, `adapters`, `proto`, `conformance` and
`cmd/kernelctl`) follows semantic versioning, as described in
[the compatibility policy](https://gopcorn.github.io/compatibility/). The newest release of the newest major version gets
every fix. When a new major version comes out, the old major version gets fixes for
security problems for 12 months.

## Before you run the kernel

Read <https://gopcorn.github.io/operate/hardening/> and <https://gopcorn.github.io/security/>. The
kernel holds your database credentials and can call every feature: protect it as you
protect a database server. Set `KERNEL_ENV=production` so the kernel refuses to start with
an unsafe setup.
