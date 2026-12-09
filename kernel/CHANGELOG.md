# Changelog

## [0.1.4](https://github.com/gopcorn/kernel/compare/kernel/v0.1.3...kernel/v0.1.4) (2026-12-09)


### Features

* **kernel:** add Enabled and trace inject/extract for socket features ([d5af5dd](https://github.com/gopcorn/kernel/commit/d5af5dd6b2c2340c6687c215a259658a1bcad7d7))

## [0.1.3](https://github.com/gopcorn/kernel/compare/kernel/v0.1.2...kernel/v0.1.3) (2026-12-08)


### Features

* **kernel:** admin dashboard ([e44d423](https://github.com/gopcorn/kernel/commit/e44d423027619f449c086485e3b1f50a04b9fa1c))
* **kernel:** replace the admin page with a dashboard ([3023e19](https://github.com/gopcorn/kernel/commit/3023e191d54e96f24df06b81de2f1151714dd050))

## [0.1.2](https://github.com/gopcorn/kernel/compare/kernel/v0.1.1...kernel/v0.1.2) (2026-12-08)


### Features

* **kernel:** add a policy file that makes operations stricter ([06ef63b](https://github.com/gopcorn/kernel/commit/06ef63b6d9bacba811acb45a4fab9314e6b07e07))
* **kernel:** add kernel/auth, sign-in providers from a config file ([0454508](https://github.com/gopcorn/kernel/commit/0454508816d854624f825ae6577fde80d6179eda))
* **kernel:** enforce Op.Requires and list it in the catalog ([6735188](https://github.com/gopcorn/kernel/commit/673518810e5ad747e1b2def5de829136edbdc596))
* **kernel:** pass only listed headers and run operation guards ([2d49a6c](https://github.com/gopcorn/kernel/commit/2d49a6c703e91fa1a454ec0ff8e88ce53b4ae82b))
* pluggable authentication and authorization (auth phases 1-4) ([7c6ef2c](https://github.com/gopcorn/kernel/commit/7c6ef2cf3789ef2e56fed6a6d9d10023022cb9e6))
* sign-in providers from a config file (auth phase 2) ([e7d297f](https://github.com/gopcorn/kernel/commit/e7d297fa3256a1b86e2e6ac6a2a88760f3cc4380))


### Bug Fixes

* **kernel:** stop request headers and credentials reaching the wrong code ([684d31a](https://github.com/gopcorn/kernel/commit/684d31a00846ca6b3b622a97cedb08cf2c2551ea))
* require the released sdk v0.1.3 and proto v0.1.1 ([84a9800](https://github.com/gopcorn/kernel/commit/84a980067532e84af9e40075af63900e85200ec3))
* require the released sdk v0.1.3 and proto v0.1.1 ([fda0fc8](https://github.com/gopcorn/kernel/commit/fda0fc833402c20ff3b7bc1e121290ff82c20a3b))

## [0.1.1](https://github.com/gopcorn/kernel/compare/kernel/v0.1.0...kernel/v0.1.1) (2026-12-03)


### Features

* adapter contract tests, MariaDB and Valkey, and Store/Cache/Bus for remote features ([1b62a28](https://github.com/gopcorn/kernel/commit/1b62a28561eea1e429fd52804802a4d47edb9ff7))
* durable flags, JWT sign-in, and installable module requires ([c1f4d33](https://github.com/gopcorn/kernel/commit/c1f4d33b5480888cf9a79d832db083589acfbfc6))
* rate limits, circuit breakers, scoped admin tokens, audit log, health, Prometheus metrics and OpenTelemetry traces ([5964291](https://github.com/gopcorn/kernel/commit/5964291ed9d201edae304a41c9f638ac4771a43c))
* SQLite and MongoDB storage, NATS JetStream and Redis/Valkey Streams brokers ([f5d257d](https://github.com/gopcorn/kernel/commit/f5d257de6c10f05eadeea07ebb74061abf373093))
* tenants, rollouts, versions, admin UI, kernelctl CLI and a local dev stack ([58d50f2](https://github.com/gopcorn/kernel/commit/58d50f2321ff2cb9ac07e442489d72e9226be6f2))


### Bug Fixes

* **kernel:** require the released sdk v0.1.2 ([4f817c0](https://github.com/gopcorn/kernel/commit/4f817c0103ebda5ba6501ac70853cc181bffbac7))
* require the released sdk v0.1.2 ([febf8a8](https://github.com/gopcorn/kernel/commit/febf8a8e438f3188adb18e00499b841f2c3af9c8))

## 0.1.0 (2026-12-02)


### Features

* first complete version ([5e86009](https://github.com/gopcorn/kernel/commit/5e86009dc69be0949462482bef791dcc56181d75))
* kernel phases 3 to 13 ([854f4f1](https://github.com/gopcorn/kernel/commit/854f4f1cea5263ddfc16db852607e831a96fbd14))
