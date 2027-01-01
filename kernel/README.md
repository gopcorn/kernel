# kernel

The Go module for the kernel inside your own program (the embedded kernel):

```sh
go get github.com/gopcorn/kernel/kernel
```

Each `kernel/v...` release also has the ready-made `kernel` program as a file for Linux. It is built
from `cmd/kernel` and `adapters` at the same commit, so a fix in those modules reaches the Linux file
only with a new release of this module.

- [Put the kernel in your own program](https://gopcorn.github.io/reference/embedded/)
- [Install the ready-made program](https://gopcorn.github.io/getting-started/#install-the-kernel-program)
