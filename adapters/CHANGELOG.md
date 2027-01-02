# Changelog

## [1.4.2](https://github.com/gopcorn/kernel/compare/adapters/v1.4.1...adapters/v1.4.2) (2027-01-02)


### Bug Fixes

* **adapters:** keep the mode of a log file when it is compressed ([abad4a9](https://github.com/gopcorn/kernel/commit/abad4a9f0260c0088135dd81baf5d69302e24a45))

## [1.4.1](https://github.com/gopcorn/kernel/compare/adapters/v1.4.0...adapters/v1.4.1) (2027-01-01)


### Bug Fixes

* **deps:** update OpenTelemetry to v1.48.0 ([#185](https://github.com/gopcorn/kernel/issues/185)) ([5ac9f08](https://github.com/gopcorn/kernel/commit/5ac9f08699711f98c410bcd6ec2ac8f1c67c2180))

## [1.4.0](https://github.com/gopcorn/kernel/compare/adapters/v1.3.0...adapters/v1.4.0) (2026-12-22)


### Features

* serve kernel log lines on GET /admin/logs ([ee5a850](https://github.com/gopcorn/kernel/commit/ee5a8509bf6345d0488583c5925ea05241e6c30e))

## [1.3.0](https://github.com/gopcorn/kernel/compare/adapters/v1.2.0...adapters/v1.3.0) (2026-12-19)


### Features

* dashboard redesign, operation switch, alerts, call and failure views ([65209ff](https://github.com/gopcorn/kernel/commit/65209ffb4b2197a4eee5b06a8b34eb86190fd4ae))
* **kernel:** history, error codes and quantiles for the dashboard ([085bedb](https://github.com/gopcorn/kernel/commit/085bedbe52dd3ee916e687ad61cdb70a9e28eecd))

## [1.2.0](https://github.com/gopcorn/kernel/compare/adapters/v1.1.2...adapters/v1.2.0) (2026-12-18)


### Features

* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* configurable logging with rotation, audit rotation, runtime log level ([e5fd90f](https://github.com/gopcorn/kernel/commit/e5fd90fde46d38c1680f033a0e0f536ab558738d))
* exclusive runners, one kernel instance at a time through a Postgres, Redis or in-process lock ([aacad92](https://github.com/gopcorn/kernel/commit/aacad92c90b5d0f8b386bb730f69f87d67a9147a))
* leave batteries out of the kernel binary (kernelctl build --without), temporal config in its own package ([9b9528c](https://github.com/gopcorn/kernel/commit/9b9528c0f1ad15fb0d17dacdc2f05ec0945a4b2a))
* Prometheus metrics beyond requests ([17e9838](https://github.com/gopcorn/kernel/commit/17e98383e91401ba05be481cd33c284db8b9b92d))
* Temporal workflows and steps join the request's OpenTelemetry trace ([15026b5](https://github.com/gopcorn/kernel/commit/15026b5a442e04470bd7449e7f50752c69455198))
* Temporal workflows managed by the kernel ([96c0238](https://github.com/gopcorn/kernel/commit/96c023850cea6983a5370952bf1823da9144a848))

## [1.1.2](https://github.com/gopcorn/kernel/compare/adapters/v1.1.1...adapters/v1.1.2) (2026-12-16)


### Bug Fixes

* retract v1.1.0 of kernel, client, adapters and conformance ([5306a61](https://github.com/gopcorn/kernel/commit/5306a61a614998a61387d1952f3516d3460d70d4))
* retract v1.1.0 of kernel, client, adapters and conformance ([95521d2](https://github.com/gopcorn/kernel/commit/95521d2a0ad47ef9fc23e9c667585ac16ef1d505))

## [1.1.1](https://github.com/gopcorn/kernel/compare/adapters/v1.1.0...adapters/v1.1.1) (2026-12-15)


### Bug Fixes

* require sdk and proto 1.1.0 in the modules that use the callback APIs ([ca6709a](https://github.com/gopcorn/kernel/commit/ca6709ab81d161db50a51ab1e50e9e4bedb70c34))
* require sdk and proto 1.1.0 in the modules that use the callback APIs ([595bc8d](https://github.com/gopcorn/kernel/commit/595bc8d261f270ab06e80f378cb7adc742638fb5))

## [1.1.0](https://github.com/gopcorn/kernel/compare/adapters/v1.0.0...adapters/v1.1.0) (2026-12-15)


### Features

* authenticated callbacks: signed callback URLs, one-time use, Op.Callback ([5b0be12](https://github.com/gopcorn/kernel/commit/5b0be12056800a08b1ab345ceda25ea39c39db39))
* data integrity and isolation: MariaDB outbox, derived passwords, sdk.Once ([b6ba1fb](https://github.com/gopcorn/kernel/commit/b6ba1fb3285f2b963efcec346747ee5856635231))
* security hardening phases 0-4 (production mode, abuse controls, data integrity, CI) ([1f7c5b5](https://github.com/gopcorn/kernel/commit/1f7c5b571f7e23d988a04c72e2949e9cbd81fa50))

## [1.0.0](https://github.com/gopcorn/kernel/compare/adapters/v0.1.4...adapters/v1.0.0) (2026-12-10)


### Bug Fixes

* **adapters:** the API is stable from 1.0.0 ([5cc36d2](https://github.com/gopcorn/kernel/commit/5cc36d2602dbcec613ae3e0b5eac03e3da97ee53))
* mark the API as stable from 1.0.0 ([5df5278](https://github.com/gopcorn/kernel/commit/5df527865ddf55731e2c44cf8dd932db3d776bc8))

## [0.1.4](https://github.com/gopcorn/kernel/compare/adapters/v0.1.3...adapters/v0.1.4) (2026-12-09)


### Features

* **adapters:** one database user for each feature's SQL on MariaDB ([336a20a](https://github.com/gopcorn/kernel/commit/336a20acbd5bcbadac062ab2a1fd20fa955d592f))
* admin API for processes, events, storage, audit, tokens, keys, security and limits ([3b3577e](https://github.com/gopcorn/kernel/commit/3b3577eb8f5e128d7c3ed6f2c6584a084207cc33))
* road to v1 (phases 1 to 5): security, compatibility, speed, admin UI, hardening ([9662a1c](https://github.com/gopcorn/kernel/commit/9662a1c374c7e23e4ba9753cbdd253bc17c0feeb))
* shared rate limits through Redis, secrets from files with reload, chaos test and nightly job ([b6f19cf](https://github.com/gopcorn/kernel/commit/b6f19cf1fd04e9c23f3f1e1ee12da83f062cb5f2))

## [0.1.3](https://github.com/gopcorn/kernel/compare/adapters/v0.1.2...adapters/v0.1.3) (2026-12-09)


### Features

* **adapters:** name SQL columns and map no-rows to sdk.ErrNotFound ([0029dc5](https://github.com/gopcorn/kernel/commit/0029dc5dfd30b7d26b316438e3981beb2a2499aa))

## [0.1.2](https://github.com/gopcorn/kernel/compare/adapters/v0.1.1...adapters/v0.1.2) (2026-12-08)


### Bug Fixes

* **adapters:** wait for a new Kafka topic before the first publish ([98e6b8f](https://github.com/gopcorn/kernel/commit/98e6b8f5211995e3d3d3113d9d39dac5ffa1e003))
* **adapters:** wait for a new Kafka topic before the first publish ([5745188](https://github.com/gopcorn/kernel/commit/57451889e8881190a877fe72404ef0d256415c9f))

## [0.1.1](https://github.com/gopcorn/kernel/compare/adapters/v0.1.0...adapters/v0.1.1) (2026-12-03)


### Features

* adapter contract tests, MariaDB and Valkey, and Store/Cache/Bus for remote features ([1b62a28](https://github.com/gopcorn/kernel/commit/1b62a28561eea1e429fd52804802a4d47edb9ff7))
* durable flags, JWT sign-in, and installable module requires ([c1f4d33](https://github.com/gopcorn/kernel/commit/c1f4d33b5480888cf9a79d832db083589acfbfc6))
* RabbitMQ and Kafka brokers with outbox relay, retries and dead letters ([4f1ca0b](https://github.com/gopcorn/kernel/commit/4f1ca0b11a7492e47d7aebf99f2d2584779b1ff4))
* rate limits, circuit breakers, scoped admin tokens, audit log, health, Prometheus metrics and OpenTelemetry traces ([5964291](https://github.com/gopcorn/kernel/commit/5964291ed9d201edae304a41c9f638ac4771a43c))
* SQLite and MongoDB storage, NATS JetStream and Redis/Valkey Streams brokers ([f5d257d](https://github.com/gopcorn/kernel/commit/f5d257de6c10f05eadeea07ebb74061abf373093))
* tenants, rollouts, versions, admin UI, kernelctl CLI and a local dev stack ([58d50f2](https://github.com/gopcorn/kernel/commit/58d50f2321ff2cb9ac07e442489d72e9226be6f2))


### Bug Fixes

* client and adapters require released versions ([14275d8](https://github.com/gopcorn/kernel/commit/14275d8823671c7dd98a8030a2a127bd3e9889e5))
* **client,adapters:** require released versions ([75e2774](https://github.com/gopcorn/kernel/commit/75e27749559e48a92910164a940af275333f0863))
* **kernel:** require the released sdk v0.1.2 ([4f817c0](https://github.com/gopcorn/kernel/commit/4f817c0103ebda5ba6501ac70853cc181bffbac7))
* require the released sdk v0.1.2 ([febf8a8](https://github.com/gopcorn/kernel/commit/febf8a8e438f3188adb18e00499b841f2c3af9c8))

## 0.1.0 (2026-12-03)


### Features

* first complete version ([5e86009](https://github.com/gopcorn/kernel/commit/5e86009dc69be0949462482bef791dcc56181d75))
* kernel phases 3 to 13 ([854f4f1](https://github.com/gopcorn/kernel/commit/854f4f1cea5263ddfc16db852607e831a96fbd14))
