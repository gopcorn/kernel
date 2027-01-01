# Changelog

## [1.9.3](https://github.com/gopcorn/kernel/compare/kernel/v1.9.2...kernel/v1.9.3) (2027-01-01)


### Bug Fixes

* **kernel:** release the Linux files with OpenTelemetry v1.48.0 ([#188](https://github.com/gopcorn/kernel/issues/188)) ([3258164](https://github.com/gopcorn/kernel/commit/3258164715c2c71a70de944485e567ef7fe43df9))

## [1.9.2](https://github.com/gopcorn/kernel/compare/kernel/v1.9.1...kernel/v1.9.2) (2026-12-23)


### Bug Fixes

* **kernel:** show the version without the kernel/ tag prefix ([#176](https://github.com/gopcorn/kernel/issues/176)) ([f0e5e7d](https://github.com/gopcorn/kernel/commit/f0e5e7d63bb42324c6199598c3a61b317017de65))

## [1.9.1](https://github.com/gopcorn/kernel/compare/kernel/v1.9.0...kernel/v1.9.1) (2026-12-22)


### Bug Fixes

* **kernel:** say that the ready-made kernel reads admin tokens from the file only ([b497a69](https://github.com/gopcorn/kernel/commit/b497a6941ec06c2513e1c0f635d27fa896d67e6e))

## [1.9.0](https://github.com/gopcorn/kernel/compare/kernel/v1.8.0...kernel/v1.9.0) (2026-12-22)


### ⚠ BREAKING CHANGES

* **cmd/kernel:** remove KERNEL_ADMIN_TOKEN, read admin tokens from a file only ([#165](https://github.com/gopcorn/kernel/issues/165))

### Features

* **cmd/kernel:** remove KERNEL_ADMIN_TOKEN, read admin tokens from a file only ([#165](https://github.com/gopcorn/kernel/issues/165)) ([acb3903](https://github.com/gopcorn/kernel/commit/acb3903ee1db7a6b0c085f6f105da0167b33fa83))


### Documentation

* **kernel:** say where the ready-made kernel reads admin tokens ([f3da3e1](https://github.com/gopcorn/kernel/commit/f3da3e19c05b1b9fdc0784ea09f3c8b51ad2d349))

## [1.8.0](https://github.com/gopcorn/kernel/compare/kernel/v1.7.0...kernel/v1.8.0) (2026-12-22)


### Features

* serve kernel log lines on GET /admin/logs ([ee5a850](https://github.com/gopcorn/kernel/commit/ee5a8509bf6345d0488583c5925ea05241e6c30e))

## [1.7.0](https://github.com/gopcorn/kernel/compare/kernel/v1.6.0...kernel/v1.7.0) (2026-12-20)


### ⚠ BREAKING CHANGES

* dashboard is now different

### Features

* dashboard is now different ([86ec422](https://github.com/gopcorn/kernel/commit/86ec4229956e69f2de871a57d50604063c8eac90))

## [1.6.0](https://github.com/gopcorn/kernel/compare/kernel/v1.5.0...kernel/v1.6.0) (2026-12-19)


### Features

* **kernel, cmd/kernel:** /readyz fails when a features process is gone or none has joined ([d7d1f8c](https://github.com/gopcorn/kernel/commit/d7d1f8c24842e3dadc8bdd68b848166df4b16ef5))
* **kernel, cmd/kernel:** instance id (KERNEL_INSTANCE_ID, default the host name) ([8583585](https://github.com/gopcorn/kernel/commit/85835859a54934ee3819192b94cec7b105471c03))
* **kernel, cmd/kernel:** trusted proxies, KERNEL_TRUSTED_PROXIES ([ab5d1af](https://github.com/gopcorn/kernel/commit/ab5d1af3d2154cd7c7c74a3e119165797688b64c))

## [1.5.0](https://github.com/gopcorn/kernel/compare/kernel/v1.4.0...kernel/v1.5.0) (2026-12-19)


### Features

* dashboard redesign, operation switch, alerts, call and failure views ([65209ff](https://github.com/gopcorn/kernel/commit/65209ffb4b2197a4eee5b06a8b34eb86190fd4ae))
* **kernel, cmd/kernel:** alert rules, GET /admin/alerts, KERNEL_ALERTS_FILE and KERNEL_ALERT_WEBHOOK ([e4c06e4](https://github.com/gopcorn/kernel/commit/e4c06e41a212d6e5a95211b84d3dd20245dc0e0d))
* **kernel/ui:** charts read /admin/timeseries with a range selector, admin-change markers, and a fallback for older kernels ([ce147bf](https://github.com/gopcorn/kernel/commit/ce147bfdb1e760fa4b22f524bb152647719e55d2))
* **kernel/ui:** new dashboard shell, run and system pages, operation page, palette, dark mode ([2c01544](https://github.com/gopcorn/kernel/commit/2c0154494bfeed27fc0099152387e529d508d5ad))
* **kernel/ui:** operation switch, call chain, failed calls and firing alerts ([d946c65](https://github.com/gopcorn/kernel/commit/d946c65b84227614a99e087d395b797e1ed7666b))
* **kernel:** count calls between features, GET /admin/calls and kernel_feature_calls_total ([33e5a22](https://github.com/gopcorn/kernel/commit/33e5a22a8cff9978ffd0ff36aacf6b697f1b020e))
* **kernel:** history, error codes and quantiles for the dashboard ([085bedb](https://github.com/gopcorn/kernel/commit/085bedbe52dd3ee916e687ad61cdb70a9e28eecd))
* **kernel:** keep the last 200 failed calls, GET /admin/failures (no bodies, no error text) ([e26a621](https://github.com/gopcorn/kernel/commit/e26a621e4060fe7dde04bd2bb2acc470ed85c635))
* **kernel:** switch one operation off with PUT /admin/operations/{feature}/{op} ([819a6fa](https://github.com/gopcorn/kernel/commit/819a6fae7c85e951abeaf85a0fdb24d72b1dee9d))


### Bug Fixes

* **kernel:** require sdk 1.4.0, which has StatusCode ([148efb8](https://github.com/gopcorn/kernel/commit/148efb89ce5435caba20593f3a297db0241690e4))

## [1.4.0](https://github.com/gopcorn/kernel/compare/kernel/v1.3.0...kernel/v1.4.0) (2026-12-19)


### Features

* **kernel:** stop at startup when a feature has SQL migrations and the storage has no SQL ([79324f9](https://github.com/gopcorn/kernel/commit/79324f9c23206f787892aba8aa394df2f6ba4daf))
* sdk.InSQL and a startup check for SQL migrations without SQL ([9aa9cf6](https://github.com/gopcorn/kernel/commit/9aa9cf6c0338aee52dd835082e4bf21c1ab760b5))

## [1.3.0](https://github.com/gopcorn/kernel/compare/kernel/v1.2.0...kernel/v1.3.0) (2026-12-18)


### Features

* admin workflows for features-process engines; kernel-held locks for exclusive runners ([d0538d0](https://github.com/gopcorn/kernel/commit/d0538d03cbb976170289e928421ddf63a51c9923))
* **kernel,client,proto:** admin workflows reach the engine of a features process; the kernel holds the locks of exclusive runners ([39ef622](https://github.com/gopcorn/kernel/commit/39ef622219ff237753d2e5708f082a2af766f37a))

## [1.2.0](https://github.com/gopcorn/kernel/compare/kernel/v1.1.2...kernel/v1.2.0) (2026-12-18)


### Features

* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* configurable logging with rotation, audit rotation, runtime log level ([e5fd90f](https://github.com/gopcorn/kernel/commit/e5fd90fde46d38c1680f033a0e0f536ab558738d))
* exclusive runners, one kernel instance at a time through a Postgres, Redis or in-process lock ([aacad92](https://github.com/gopcorn/kernel/commit/aacad92c90b5d0f8b386bb730f69f87d67a9147a))
* layered config, per-feature config and config compiled into the binary ([2e12995](https://github.com/gopcorn/kernel/commit/2e129952ae41890c4dcd2f7885c582d2cd75e43f))
* production checks for the new sections, /admin/info, feature config in the catalog, docs ([88e021a](https://github.com/gopcorn/kernel/commit/88e021ae4e3c8984f8bc0ea54215d6f16e6366fb))
* Prometheus metrics beyond requests ([17e9838](https://github.com/gopcorn/kernel/commit/17e98383e91401ba05be481cd33c284db8b9b92d))
* Runner, the supervised background work of a feature ([93a60f4](https://github.com/gopcorn/kernel/commit/93a60f436e80ee5f4ea0e7129806b423cfd26e15))
* workflows in the sdk, the kernel and the features process ([6be1724](https://github.com/gopcorn/kernel/commit/6be1724dd80c1da513c20957d1313b0b577f1c47))

## [1.1.2](https://github.com/gopcorn/kernel/compare/kernel/v1.1.1...kernel/v1.1.2) (2026-12-16)


### Bug Fixes

* retract v1.1.0 of kernel, client, adapters and conformance ([5306a61](https://github.com/gopcorn/kernel/commit/5306a61a614998a61387d1952f3516d3460d70d4))
* retract v1.1.0 of kernel, client, adapters and conformance ([95521d2](https://github.com/gopcorn/kernel/commit/95521d2a0ad47ef9fc23e9c667585ac16ef1d505))

## [1.1.1](https://github.com/gopcorn/kernel/compare/kernel/v1.1.0...kernel/v1.1.1) (2026-12-15)


### Bug Fixes

* require sdk and proto 1.1.0 in the modules that use the callback APIs ([ca6709a](https://github.com/gopcorn/kernel/commit/ca6709ab81d161db50a51ab1e50e9e4bedb70c34))
* require sdk and proto 1.1.0 in the modules that use the callback APIs ([595bc8d](https://github.com/gopcorn/kernel/commit/595bc8d261f270ab06e80f378cb7adc742638fb5))

## [1.1.0](https://github.com/gopcorn/kernel/compare/kernel/v1.0.0...kernel/v1.1.0) (2026-12-15)


### Features

* authenticated callbacks: signed callback URLs, one-time use, Op.Callback ([5b0be12](https://github.com/gopcorn/kernel/commit/5b0be12056800a08b1ab345ceda25ea39c39db39))
* data integrity and isolation: MariaDB outbox, derived passwords, sdk.Once ([b6ba1fb](https://github.com/gopcorn/kernel/commit/b6ba1fb3285f2b963efcec346747ee5856635231))
* **kernel:** abuse controls: capped sign-in delay, production limit defaults, rate backend failure policy ([fa73d19](https://github.com/gopcorn/kernel/commit/fa73d19109323cc4da0f0b49ba97c1c9896541bb))
* **kernel:** traffic graph on the dashboard overview ([c716ca1](https://github.com/gopcorn/kernel/commit/c716ca113c291a3bfde9ff9903e4d0dfe9bedaef))
* security hardening phases 0-4 (production mode, abuse controls, data integrity, CI) ([1f7c5b5](https://github.com/gopcorn/kernel/commit/1f7c5b571f7e23d988a04c72e2949e9cbd81fa50))
* traffic graph on the dashboard, sdk Gated functions ([b1e9421](https://github.com/gopcorn/kernel/commit/b1e942153e08072a76a773cc881477f2fa4f18cd))

## [1.0.0](https://github.com/gopcorn/kernel/compare/kernel/v0.1.5...kernel/v1.0.0) (2026-12-10)


### ⚠ BREAKING CHANGES

* kernel/auth.Provider is unexported.
* kernel.Rule is now kernel.RateRule and RuleInfo is RateRuleInfo. WithAdminToken is removed: use WithAdminTokens(AdminToken{Name: "admin", Token: t, Scopes: []string{"*"}}). Kernel.TracingOn, InjectTrace, ExtractTrace and kernel.ForwardedRequest moved to Kernel.Bridge().

### Features

* API review for 1.0: RateRule, WithAdminTokens only, Kernel.Bridge for socket helpers ([4aa6026](https://github.com/gopcorn/kernel/commit/4aa602686ea86581837473f368b7234a1148d753))
* auth.Provider is no longer exported; nothing took it ([df9c991](https://github.com/gopcorn/kernel/commit/df9c991cf24931d158cd14f156052bfea281b22d))

## [0.1.5](https://github.com/gopcorn/kernel/compare/kernel/v0.1.4...kernel/v0.1.5) (2026-12-09)


### Features

* admin API for processes, events, storage, audit, tokens, keys, security and limits ([3b3577e](https://github.com/gopcorn/kernel/commit/3b3577eb8f5e128d7c3ed6f2c6584a084207cc33))
* block an address after failed admin sign-ins, socket secret and user allow-list, fuzz tests, vulnerability and provenance checks in CI ([c9f14aa](https://github.com/gopcorn/kernel/commit/c9f14aa72931ac977ec93bee28a6547e76da038e))
* **kernel:** admin page with Events, Storage and Audit, tokens and keys, security summary and limits ([2ee4fe8](https://github.com/gopcorn/kernel/commit/2ee4fe82d007db998c58d95aaec3a56da67ccd01))
* **kernel:** Replace loads a feature after Start, with generations ([35e2a2f](https://github.com/gopcorn/kernel/commit/35e2a2fec0cd57a2e13ecdaa4413eaa84c520cc7))
* **kernel:** serve the admin routes on their own handler ([c16cdc1](https://github.com/gopcorn/kernel/commit/c16cdc17978632de3e0d7f624251eca2cd0e0eb1))
* road to v1 (phases 1 to 5): security, compatibility, speed, admin UI, hardening ([9662a1c](https://github.com/gopcorn/kernel/commit/9662a1c374c7e23e4ba9753cbdd253bc17c0feeb))
* shared rate limits through Redis, secrets from files with reload, chaos test and nightly job ([b6f19cf](https://github.com/gopcorn/kernel/commit/b6f19cf1fd04e9c23f3f1e1ee12da83f062cb5f2))


### Performance Improvements

* long-lived streams for calls to a features process, writes in InTx without waiting ([94ec7a5](https://github.com/gopcorn/kernel/commit/94ec7a559080660bd63472b508a5e28fc544ce65))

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
