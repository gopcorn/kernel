# Changelog

## [1.3.1](https://github.com/gopcorn/kernel/compare/client/v1.3.0...client/v1.3.1) (2027-01-02)


### Bug Fixes

* **client:** log when the features socket stops serving ([310a1d3](https://github.com/gopcorn/kernel/commit/310a1d3d6657100ebae447182e06aa52775f9bbc))

## [1.3.0](https://github.com/gopcorn/kernel/compare/client/v1.2.0...client/v1.3.0) (2026-12-18)


### Features

* admin workflows for features-process engines; kernel-held locks for exclusive runners ([d0538d0](https://github.com/gopcorn/kernel/commit/d0538d03cbb976170289e928421ddf63a51c9923))
* **kernel,client,proto:** admin workflows reach the engine of a features process; the kernel holds the locks of exclusive runners ([39ef622](https://github.com/gopcorn/kernel/commit/39ef622219ff237753d2e5708f082a2af766f37a))


### Bug Fixes

* **client:** require proto 1.3.0 ([17aa737](https://github.com/gopcorn/kernel/commit/17aa737be832b531a63948b92a2ec1a4500fee0c))
* **client:** require proto 1.3.0 ([882e253](https://github.com/gopcorn/kernel/commit/882e253a4b5704f2922ddb2c3e793e25536f0dd8))

## [1.2.0](https://github.com/gopcorn/kernel/compare/client/v1.1.2...client/v1.2.0) (2026-12-18)


### Features

* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* exclusive runners, one kernel instance at a time through a Postgres, Redis or in-process lock ([aacad92](https://github.com/gopcorn/kernel/commit/aacad92c90b5d0f8b386bb730f69f87d67a9147a))
* layered config, per-feature config and config compiled into the binary ([2e12995](https://github.com/gopcorn/kernel/commit/2e129952ae41890c4dcd2f7885c582d2cd75e43f))
* Runner, the supervised background work of a feature ([93a60f4](https://github.com/gopcorn/kernel/commit/93a60f436e80ee5f4ea0e7129806b423cfd26e15))
* workflows in the sdk, the kernel and the features process ([6be1724](https://github.com/gopcorn/kernel/commit/6be1724dd80c1da513c20957d1313b0b577f1c47))

## [1.1.2](https://github.com/gopcorn/kernel/compare/client/v1.1.1...client/v1.1.2) (2026-12-16)


### Bug Fixes

* retract v1.1.0 of kernel, client, adapters and conformance ([5306a61](https://github.com/gopcorn/kernel/commit/5306a61a614998a61387d1952f3516d3460d70d4))
* retract v1.1.0 of kernel, client, adapters and conformance ([95521d2](https://github.com/gopcorn/kernel/commit/95521d2a0ad47ef9fc23e9c667585ac16ef1d505))

## [1.1.1](https://github.com/gopcorn/kernel/compare/client/v1.1.0...client/v1.1.1) (2026-12-15)


### Bug Fixes

* require sdk and proto 1.1.0 in the modules that use the callback APIs ([ca6709a](https://github.com/gopcorn/kernel/commit/ca6709ab81d161db50a51ab1e50e9e4bedb70c34))
* require sdk and proto 1.1.0 in the modules that use the callback APIs ([595bc8d](https://github.com/gopcorn/kernel/commit/595bc8d261f270ab06e80f378cb7adc742638fb5))

## [1.1.0](https://github.com/gopcorn/kernel/compare/client/v1.0.0...client/v1.1.0) (2026-12-15)


### Features

* authenticated callbacks: signed callback URLs, one-time use, Op.Callback ([5b0be12](https://github.com/gopcorn/kernel/commit/5b0be12056800a08b1ab345ceda25ea39c39db39))
* security hardening phases 0-4 (production mode, abuse controls, data integrity, CI) ([1f7c5b5](https://github.com/gopcorn/kernel/commit/1f7c5b571f7e23d988a04c72e2949e9cbd81fa50))

## [1.0.0](https://github.com/gopcorn/kernel/compare/client/v0.1.6...client/v1.0.0) (2026-12-10)


### Bug Fixes

* **client:** join again after a kernel restart that is faster than the connection check ([8cf62a1](https://github.com/gopcorn/kernel/commit/8cf62a1bd78bb37fff4e6e9d8724d013577b4d40))
* **client:** join again after any kernel restart, also a very fast one ([d10b605](https://github.com/gopcorn/kernel/commit/d10b605998813da090b9885b9077806a0f75daa0))
* **client:** the API is stable from 1.0.0 ([b3b8c35](https://github.com/gopcorn/kernel/commit/b3b8c356f6688cd8ae0cef34519e0420b150c34b))
* mark the API as stable from 1.0.0 ([5df5278](https://github.com/gopcorn/kernel/commit/5df527865ddf55731e2c44cf8dd932db3d776bc8))

## [0.1.6](https://github.com/gopcorn/kernel/compare/client/v0.1.5...client/v0.1.6) (2026-12-09)


### Features

* block an address after failed admin sign-ins, socket secret and user allow-list, fuzz tests, vulnerability and provenance checks in CI ([c9f14aa](https://github.com/gopcorn/kernel/commit/c9f14aa72931ac977ec93bee28a6547e76da038e))
* **client:** say hello again when the kernel returns, and name the process ([7fcdd92](https://github.com/gopcorn/kernel/commit/7fcdd92d24b56b08dd6b0b85e3562cf8a0dd16ea))
* **client:** send the session of the process on every call ([7b48a22](https://github.com/gopcorn/kernel/commit/7b48a225a1f4f4318c4c163c1e496f1a871dde5c))
* refuse a broker without an outbox unless KERNEL_EVENTS=at-most-once; set socket message limits ([f1ca4ad](https://github.com/gopcorn/kernel/commit/f1ca4ad5ba92b3f1a923f8656bf8b83705438c54))
* road to v1 (phases 1 to 5): security, compatibility, speed, admin UI, hardening ([9662a1c](https://github.com/gopcorn/kernel/commit/9662a1c374c7e23e4ba9753cbdd253bc17c0feeb))


### Performance Improvements

* long-lived streams for calls to a features process, writes in InTx without waiting ([94ec7a5](https://github.com/gopcorn/kernel/commit/94ec7a559080660bd63472b508a5e28fc544ce65))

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
