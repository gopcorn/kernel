# Changelog

## [1.3.0](https://github.com/gopcorn/kernel/compare/proto/v1.2.0...proto/v1.3.0) (2026-12-18)


### Features

* admin workflows for features-process engines; kernel-held locks for exclusive runners ([d0538d0](https://github.com/gopcorn/kernel/commit/d0538d03cbb976170289e928421ddf63a51c9923))
* **kernel,client,proto:** admin workflows reach the engine of a features process; the kernel holds the locks of exclusive runners ([39ef622](https://github.com/gopcorn/kernel/commit/39ef622219ff237753d2e5708f082a2af766f37a))

## [1.2.0](https://github.com/gopcorn/kernel/compare/proto/v1.1.0...proto/v1.2.0) (2026-12-18)


### Features

* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* exclusive runners, one kernel instance at a time through a Postgres, Redis or in-process lock ([aacad92](https://github.com/gopcorn/kernel/commit/aacad92c90b5d0f8b386bb730f69f87d67a9147a))
* Runner, the supervised background work of a feature ([93a60f4](https://github.com/gopcorn/kernel/commit/93a60f436e80ee5f4ea0e7129806b423cfd26e15))
* workflows in the sdk, the kernel and the features process ([6be1724](https://github.com/gopcorn/kernel/commit/6be1724dd80c1da513c20957d1313b0b577f1c47))

## [1.1.0](https://github.com/gopcorn/kernel/compare/proto/v1.0.0...proto/v1.1.0) (2026-12-15)


### Features

* security hardening phases 0-4 (production mode, abuse controls, data integrity, CI) ([1f7c5b5](https://github.com/gopcorn/kernel/commit/1f7c5b571f7e23d988a04c72e2949e9cbd81fa50))

## [1.0.0](https://github.com/gopcorn/kernel/compare/proto/v0.1.4...proto/v1.0.0) (2026-12-10)


### Bug Fixes

* mark the API as stable from 1.0.0 ([5df5278](https://github.com/gopcorn/kernel/commit/5df527865ddf55731e2c44cf8dd932db3d776bc8))
* **proto:** the API is stable from 1.0.0 ([b5dc87b](https://github.com/gopcorn/kernel/commit/b5dc87bc40e4e54a28159785a76a84bb7f7a1389))

## [0.1.4](https://github.com/gopcorn/kernel/compare/proto/v0.1.3...proto/v0.1.4) (2026-12-09)


### Features

* block an address after failed admin sign-ins, socket secret and user allow-list, fuzz tests, vulnerability and provenance checks in CI ([c9f14aa](https://github.com/gopcorn/kernel/commit/c9f14aa72931ac977ec93bee28a6547e76da038e))
* **kernel:** Replace loads a feature after Start, with generations ([35e2a2f](https://github.com/gopcorn/kernel/commit/35e2a2fec0cd57a2e13ecdaa4413eaa84c520cc7))
* **proto:** the hello reply carries a session ([ec62fd4](https://github.com/gopcorn/kernel/commit/ec62fd45a12b7f233b3165e230d8ddf930d0eae7))
* refuse a broker without an outbox unless KERNEL_EVENTS=at-most-once; set socket message limits ([f1ca4ad](https://github.com/gopcorn/kernel/commit/f1ca4ad5ba92b3f1a923f8656bf8b83705438c54))
* road to v1 (phases 1 to 5): security, compatibility, speed, admin UI, hardening ([9662a1c](https://github.com/gopcorn/kernel/commit/9662a1c374c7e23e4ba9753cbdd253bc17c0feeb))


### Performance Improvements

* long-lived streams for calls to a features process, writes in InTx without waiting ([94ec7a5](https://github.com/gopcorn/kernel/commit/94ec7a559080660bd63472b508a5e28fc544ce65))

## [0.1.3](https://github.com/gopcorn/kernel/compare/proto/v0.1.2...proto/v0.1.3) (2026-12-09)


### Features

* **proto:** carry SQL, feature state and trace context over the socket ([7cdf52c](https://github.com/gopcorn/kernel/commit/7cdf52c2500718474201407f40095156d2979127))

## [0.1.2](https://github.com/gopcorn/kernel/compare/proto/v0.1.1...proto/v0.1.2) (2026-12-08)


### Features

* **proto:** add the feature version to HelloRequest ([5ded5ee](https://github.com/gopcorn/kernel/commit/5ded5ee12ec1ee5d0644fa2b6168c6e5581b920b))


### Bug Fixes

* Validate errors, kernel install, remote versions, kernelctl formatting ([b199219](https://github.com/gopcorn/kernel/commit/b199219e1c7fa2682019fdb5d63d3851f3af2300))

## [0.1.1](https://github.com/gopcorn/kernel/compare/proto/v0.1.0...proto/v0.1.1) (2026-12-08)


### Features

* pluggable authentication and authorization (auth phases 1-4) ([7c6ef2c](https://github.com/gopcorn/kernel/commit/7c6ef2cf3789ef2e56fed6a6d9d10023022cb9e6))
* **proto:** carry op headers, guard specs and forwarded headers ([c3abc21](https://github.com/gopcorn/kernel/commit/c3abc217abe5bdb136cd3f0c191b9f6eaa6518a8))
* **proto:** carry required scopes and caller scopes ([5397706](https://github.com/gopcorn/kernel/commit/5397706f07f6e985990780f6b893cbaf071ba362))


### Bug Fixes

* **proto:** confirm enforced checks in HelloReply, send the HMAC window in ms ([6889001](https://github.com/gopcorn/kernel/commit/68890011d59613e79b45922c6798a8e7445fbdf5))

## 0.1.0 (2026-12-03)


### Features

* adapter contract tests, MariaDB and Valkey, and Store/Cache/Bus for remote features ([1b62a28](https://github.com/gopcorn/kernel/commit/1b62a28561eea1e429fd52804802a4d47edb9ff7))
* first complete version ([5e86009](https://github.com/gopcorn/kernel/commit/5e86009dc69be0949462482bef791dcc56181d75))
* kernel phases 3 to 13 ([854f4f1](https://github.com/gopcorn/kernel/commit/854f4f1cea5263ddfc16db852607e831a96fbd14))
* tenants, rollouts, versions, admin UI, kernelctl CLI and a local dev stack ([58d50f2](https://github.com/gopcorn/kernel/commit/58d50f2321ff2cb9ac07e442489d72e9226be6f2))
