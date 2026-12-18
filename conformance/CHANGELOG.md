# Changelog

## [1.2.0](https://github.com/gopcorn/kernel/compare/conformance/v1.1.2...conformance/v1.2.0) (2026-12-18)


### Features

* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* exclusive runners, one kernel instance at a time through a Postgres, Redis or in-process lock ([aacad92](https://github.com/gopcorn/kernel/commit/aacad92c90b5d0f8b386bb730f69f87d67a9147a))
* Runner, the supervised background work of a feature ([93a60f4](https://github.com/gopcorn/kernel/commit/93a60f436e80ee5f4ea0e7129806b423cfd26e15))
* Temporal workflows managed by the kernel ([96c0238](https://github.com/gopcorn/kernel/commit/96c023850cea6983a5370952bf1823da9144a848))

## [1.1.2](https://github.com/gopcorn/kernel/compare/conformance/v1.1.1...conformance/v1.1.2) (2026-12-16)


### Bug Fixes

* retract v1.1.0 of kernel, client, adapters and conformance ([5306a61](https://github.com/gopcorn/kernel/commit/5306a61a614998a61387d1952f3516d3460d70d4))
* retract v1.1.0 of kernel, client, adapters and conformance ([95521d2](https://github.com/gopcorn/kernel/commit/95521d2a0ad47ef9fc23e9c667585ac16ef1d505))

## [1.1.1](https://github.com/gopcorn/kernel/compare/conformance/v1.1.0...conformance/v1.1.1) (2026-12-15)


### Bug Fixes

* require sdk and proto 1.1.0 in the modules that use the callback APIs ([ca6709a](https://github.com/gopcorn/kernel/commit/ca6709ab81d161db50a51ab1e50e9e4bedb70c34))
* require sdk and proto 1.1.0 in the modules that use the callback APIs ([595bc8d](https://github.com/gopcorn/kernel/commit/595bc8d261f270ab06e80f378cb7adc742638fb5))

## [1.1.0](https://github.com/gopcorn/kernel/compare/conformance/v1.0.0...conformance/v1.1.0) (2026-12-15)


### Features

* authenticated callbacks: signed callback URLs, one-time use, Op.Callback ([5b0be12](https://github.com/gopcorn/kernel/commit/5b0be12056800a08b1ab345ceda25ea39c39db39))
* security hardening phases 0-4 (production mode, abuse controls, data integrity, CI) ([1f7c5b5](https://github.com/gopcorn/kernel/commit/1f7c5b571f7e23d988a04c72e2949e9cbd81fa50))

## [1.0.0](https://github.com/gopcorn/kernel/compare/conformance/v0.1.2...conformance/v1.0.0) (2026-12-10)


### Bug Fixes

* **conformance:** the API is stable from 1.0.0 ([0d33c19](https://github.com/gopcorn/kernel/commit/0d33c1915ae2d8676baa197ba240de1fda814ace))
* mark the API as stable from 1.0.0 ([5df5278](https://github.com/gopcorn/kernel/commit/5df527865ddf55731e2c44cf8dd932db3d776bc8))

## [0.1.2](https://github.com/gopcorn/kernel/compare/conformance/v0.1.1...conformance/v0.1.2) (2026-12-08)


### Features

* **conformance:** add RunPolicy for kernels that support policy files ([9559d1e](https://github.com/gopcorn/kernel/commit/9559d1e12db91c38670d8fa25c8ca29d7b92b536))
* **conformance:** cover headers and guards ([c3db36a](https://github.com/gopcorn/kernel/commit/c3db36aa0aba4a82a8efeaa56c2d44bd36738d62))
* **conformance:** cover required scopes ([4aa37ba](https://github.com/gopcorn/kernel/commit/4aa37ba475f8c340d46b20989d11570eec5575b0))
* pluggable authentication and authorization (auth phases 1-4) ([7c6ef2c](https://github.com/gopcorn/kernel/commit/7c6ef2cf3789ef2e56fed6a6d9d10023022cb9e6))


### Bug Fixes

* require the released sdk v0.1.3 and proto v0.1.1 ([84a9800](https://github.com/gopcorn/kernel/commit/84a980067532e84af9e40075af63900e85200ec3))
* require the released sdk v0.1.3 and proto v0.1.1 ([fda0fc8](https://github.com/gopcorn/kernel/commit/fda0fc833402c20ff3b7bc1e121290ff82c20a3b))

## [0.1.1](https://github.com/gopcorn/kernel/compare/conformance/v0.1.0...conformance/v0.1.1) (2026-12-03)


### Features

* adapter contract tests, MariaDB and Valkey, and Store/Cache/Bus for remote features ([1b62a28](https://github.com/gopcorn/kernel/commit/1b62a28561eea1e429fd52804802a4d47edb9ff7))
* durable flags, JWT sign-in, and installable module requires ([c1f4d33](https://github.com/gopcorn/kernel/commit/c1f4d33b5480888cf9a79d832db083589acfbfc6))
* RabbitMQ and Kafka brokers with outbox relay, retries and dead letters ([4f1ca0b](https://github.com/gopcorn/kernel/commit/4f1ca0b11a7492e47d7aebf99f2d2584779b1ff4))


### Bug Fixes

* **kernel:** require the released sdk v0.1.2 ([4f817c0](https://github.com/gopcorn/kernel/commit/4f817c0103ebda5ba6501ac70853cc181bffbac7))
* require the released sdk v0.1.2 ([febf8a8](https://github.com/gopcorn/kernel/commit/febf8a8e438f3188adb18e00499b841f2c3af9c8))

## 0.1.0 (2026-12-03)


### Features

* first complete version ([5e86009](https://github.com/gopcorn/kernel/commit/5e86009dc69be0949462482bef791dcc56181d75))
* kernel phases 3 to 13 ([854f4f1](https://github.com/gopcorn/kernel/commit/854f4f1cea5263ddfc16db852607e831a96fbd14))
