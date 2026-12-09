# Changelog

## [0.1.5](https://github.com/gopcorn/kernel/compare/client/v0.1.4...client/v0.1.5) (2026-12-09)


### Features

* **client:** SQL, typed calls and trace propagation in a features process ([462524b](https://github.com/gopcorn/kernel/commit/462524bed2a5d719c36993fa11dd06474d519d66))

## [0.1.4](https://github.com/gopcorn/kernel/compare/client/v0.1.3...client/v0.1.4) (2026-12-08)


### Features

* **client:** send each feature's version to the kernel ([884f91b](https://github.com/gopcorn/kernel/commit/884f91b5a273d6987b06af0513ab7468f001daa2))


### Bug Fixes

* **client:** require sdk v0.1.4 and proto v0.1.2 ([76e9cc4](https://github.com/gopcorn/kernel/commit/76e9cc4596956628cb08fd03e536c5774d014f37))
* Validate errors, kernel install, remote versions, kernelctl formatting ([b199219](https://github.com/gopcorn/kernel/commit/b199219e1c7fa2682019fdb5d63d3851f3af2300))

## [0.1.3](https://github.com/gopcorn/kernel/compare/client/v0.1.2...client/v0.1.3) (2026-12-08)


### Features

* **client:** pass required scopes and caller scopes over the socket ([d4cfe55](https://github.com/gopcorn/kernel/commit/d4cfe55f1e91f7ebca823caa65cc09164c64ae07))
* **client:** run custom guards in the features process ([d185424](https://github.com/gopcorn/kernel/commit/d185424b76d857a4242afc1f9f28994df6cddfe9))
* pluggable authentication and authorization (auth phases 1-4) ([7c6ef2c](https://github.com/gopcorn/kernel/commit/7c6ef2cf3789ef2e56fed6a6d9d10023022cb9e6))


### Bug Fixes

* **client:** refuse to run unprotected on an older kernel ([965eb6a](https://github.com/gopcorn/kernel/commit/965eb6a44fbd71788e393bc008e91e96d0863066))
* require the released sdk v0.1.3 and proto v0.1.1 ([84a9800](https://github.com/gopcorn/kernel/commit/84a980067532e84af9e40075af63900e85200ec3))
* require the released sdk v0.1.3 and proto v0.1.1 ([fda0fc8](https://github.com/gopcorn/kernel/commit/fda0fc833402c20ff3b7bc1e121290ff82c20a3b))

## [0.1.2](https://github.com/gopcorn/kernel/compare/client/v0.1.1...client/v0.1.2) (2026-12-03)


### Bug Fixes

* client and adapters require released versions ([14275d8](https://github.com/gopcorn/kernel/commit/14275d8823671c7dd98a8030a2a127bd3e9889e5))

## [0.1.1](https://github.com/gopcorn/kernel/compare/client/v0.1.0...client/v0.1.1) (2026-12-03)


### Features

* adapter contract tests, MariaDB and Valkey, and Store/Cache/Bus for remote features ([1b62a28](https://github.com/gopcorn/kernel/commit/1b62a28561eea1e429fd52804802a4d47edb9ff7))
* tenants, rollouts, versions, admin UI, kernelctl CLI and a local dev stack ([58d50f2](https://github.com/gopcorn/kernel/commit/58d50f2321ff2cb9ac07e442489d72e9226be6f2))

## 0.1.0 (2026-12-03)


### Features

* first complete version ([5e86009](https://github.com/gopcorn/kernel/commit/5e86009dc69be0949462482bef791dcc56181d75))
* kernel phases 3 to 13 ([854f4f1](https://github.com/gopcorn/kernel/commit/854f4f1cea5263ddfc16db852607e831a96fbd14))
