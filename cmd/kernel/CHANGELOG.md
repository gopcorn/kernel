# Changelog

## [1.3.2](https://github.com/gopcorn/kernel/compare/cmd/kernel/v1.3.1...cmd/kernel/v1.3.2) (2027-01-02)


### Bug Fixes

* **cmd/kernel:** refuse a secret file whose value cannot be set ([8149cec](https://github.com/gopcorn/kernel/commit/8149ceceadcb03941a34d5c85bd08330c0178b48))

## [1.3.1](https://github.com/gopcorn/kernel/compare/cmd/kernel/v1.3.0...cmd/kernel/v1.3.1) (2027-01-01)


### Bug Fixes

* **deps:** update OpenTelemetry to v1.48.0 ([#185](https://github.com/gopcorn/kernel/issues/185)) ([5ac9f08](https://github.com/gopcorn/kernel/commit/5ac9f08699711f98c410bcd6ec2ac8f1c67c2180))

## [1.3.0](https://github.com/gopcorn/kernel/compare/cmd/kernel/v1.2.1...cmd/kernel/v1.3.0) (2026-12-27)


### Features

* **cmd/kernel:** set the size of the Postgres pool with KERNEL_DB_MAX_CONNS ([#180](https://github.com/gopcorn/kernel/issues/180)) ([3c5580e](https://github.com/gopcorn/kernel/commit/3c5580e84719a84c2e50422035f03da4e9969452))

## [1.2.1](https://github.com/gopcorn/kernel/compare/cmd/kernel/v1.2.0...cmd/kernel/v1.2.1) (2026-12-23)


### Bug Fixes

* **kernel:** show the version without the kernel/ tag prefix ([#176](https://github.com/gopcorn/kernel/issues/176)) ([f0e5e7d](https://github.com/gopcorn/kernel/commit/f0e5e7d63bb42324c6199598c3a61b317017de65))

## [1.2.0](https://github.com/gopcorn/kernel/compare/cmd/kernel/v1.1.0...cmd/kernel/v1.2.0) (2026-12-22)


### Features

* **cmd/kernelctl:** read the admin token from KERNELCTL_TOKEN ([#170](https://github.com/gopcorn/kernel/issues/170)) ([41a30a9](https://github.com/gopcorn/kernel/commit/41a30a950e29a9b141de022a8e1d86623fa91d9e))

## [1.1.0](https://github.com/gopcorn/kernel/compare/cmd/kernel/v1.0.0...cmd/kernel/v1.1.0) (2026-12-22)


### ⚠ BREAKING CHANGES

* **cmd/kernel:** remove KERNEL_ADMIN_TOKEN, read admin tokens from a file only ([#165](https://github.com/gopcorn/kernel/issues/165))

### Features

* **cmd/kernel:** remove KERNEL_ADMIN_TOKEN, read admin tokens from a file only ([#165](https://github.com/gopcorn/kernel/issues/165)) ([acb3903](https://github.com/gopcorn/kernel/commit/acb3903ee1db7a6b0c085f6f105da0167b33fa83))


### Documentation

* **cmd/kernel:** note where admin tokens come from ([ee5bc49](https://github.com/gopcorn/kernel/commit/ee5bc499182f5489c3c24f4bf16bf4b2b754aeb3))

## 1.0.0 (2026-12-22)


### ⚠ BREAKING CHANGES

* dashboard is now different
* kernel.Rule is now kernel.RateRule and RuleInfo is RateRuleInfo. WithAdminToken is removed: use WithAdminTokens(AdminToken{Name: "admin", Token: t, Scopes: []string{"*"}}). Kernel.TracingOn, InjectTrace, ExtractTrace and kernel.ForwardedRequest moved to Kernel.Bridge().

### Features

* a features process can join a running kernel; kernelctl shows process and generation ([50b6b9a](https://github.com/gopcorn/kernel/commit/50b6b9a78d8a53002883b8b8e906617592f1a8a5))
* a socket session can use only the features it said hello for ([26dbf2b](https://github.com/gopcorn/kernel/commit/26dbf2ba42608207e7d746363ae5b182250ac4c6))
* adapter contract tests, MariaDB and Valkey, and Store/Cache/Bus for remote features ([1b62a28](https://github.com/gopcorn/kernel/commit/1b62a28561eea1e429fd52804802a4d47edb9ff7))
* admin API for processes, events, storage, audit, tokens, keys, security and limits ([3b3577e](https://github.com/gopcorn/kernel/commit/3b3577eb8f5e128d7c3ed6f2c6584a084207cc33))
* admin workflows for features-process engines; kernel-held locks for exclusive runners ([d0538d0](https://github.com/gopcorn/kernel/commit/d0538d03cbb976170289e928421ddf63a51c9923))
* API review for 1.0: RateRule, WithAdminTokens only, Kernel.Bridge for socket helpers ([4aa6026](https://github.com/gopcorn/kernel/commit/4aa602686ea86581837473f368b7234a1148d753))
* authenticated callbacks: signed callback URLs, one-time use, Op.Callback ([5b0be12](https://github.com/gopcorn/kernel/commit/5b0be12056800a08b1ab345ceda25ea39c39db39))
* block an address after failed admin sign-ins, socket secret and user allow-list, fuzz tests, vulnerability and provenance checks in CI ([c9f14aa](https://github.com/gopcorn/kernel/commit/c9f14aa72931ac977ec93bee28a6547e76da038e))
* **cmd/kernel:** production mode refuses memory storage (KERNEL_STORAGE=memory accepts it) ([a61fc64](https://github.com/gopcorn/kernel/commit/a61fc645136b794fa5ca678af470795a377c7abb))
* **cmd/kernel:** report backend latency and Kafka lag in /admin/storage ([a8ab266](https://github.com/gopcorn/kernel/commit/a8ab266bea70d1186b9210623a2d19adb9382132))
* **cmd/kernel:** warn in production mode when the rate limit is counted per instance ([d32e65b](https://github.com/gopcorn/kernel/commit/d32e65b615c9dd919c50a36a6735fc99e7c734a3))
* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* configurable logging with rotation, audit rotation, runtime log level ([e5fd90f](https://github.com/gopcorn/kernel/commit/e5fd90fde46d38c1680f033a0e0f536ab558738d))
* dashboard is now different ([86ec422](https://github.com/gopcorn/kernel/commit/86ec4229956e69f2de871a57d50604063c8eac90))
* dashboard redesign, operation switch, alerts, call and failure views ([65209ff](https://github.com/gopcorn/kernel/commit/65209ffb4b2197a4eee5b06a8b34eb86190fd4ae))
* data integrity and isolation: MariaDB outbox, derived passwords, sdk.Once ([b6ba1fb](https://github.com/gopcorn/kernel/commit/b6ba1fb3285f2b963efcec346747ee5856635231))
* durable flags, JWT sign-in, and installable module requires ([c1f4d33](https://github.com/gopcorn/kernel/commit/c1f4d33b5480888cf9a79d832db083589acfbfc6))
* exclusive runners, one kernel instance at a time through a Postgres, Redis or in-process lock ([aacad92](https://github.com/gopcorn/kernel/commit/aacad92c90b5d0f8b386bb730f69f87d67a9147a))
* first complete version ([5e86009](https://github.com/gopcorn/kernel/commit/5e86009dc69be0949462482bef791dcc56181d75))
* kernel phases 3 to 13 ([854f4f1](https://github.com/gopcorn/kernel/commit/854f4f1cea5263ddfc16db852607e831a96fbd14))
* **kernel-bin:** forward headers and guards to socket features ([9c25708](https://github.com/gopcorn/kernel/commit/9c2570867bf378e3cd211517e3662115d01d327b))
* **kernel-bin:** load KERNEL_POLICY_FILE and run the policy conformance cases ([9347209](https://github.com/gopcorn/kernel/commit/9347209a116565ccdc20f795e969de30dbfa5bbb))
* **kernel-bin:** load sign-in from KERNEL_AUTH_CONFIG ([df99c96](https://github.com/gopcorn/kernel/commit/df99c9607c61c1730dc7ac010b46c69ae9e79c60))
* **kernel-bin:** read the JWT scope claim into Caller.Scopes ([3f1e62a](https://github.com/gopcorn/kernel/commit/3f1e62add4e311f7975e778d4cb6139e348ae095))
* **kernel, cmd/kernel:** /readyz fails when a features process is gone or none has joined ([d7d1f8c](https://github.com/gopcorn/kernel/commit/d7d1f8c24842e3dadc8bdd68b848166df4b16ef5))
* **kernel, cmd/kernel:** alert rules, GET /admin/alerts, KERNEL_ALERTS_FILE and KERNEL_ALERT_WEBHOOK ([e4c06e4](https://github.com/gopcorn/kernel/commit/e4c06e41a212d6e5a95211b84d3dd20245dc0e0d))
* **kernel, cmd/kernel:** instance id (KERNEL_INSTANCE_ID, default the host name) ([8583585](https://github.com/gopcorn/kernel/commit/85835859a54934ee3819192b94cec7b105471c03))
* **kernel, cmd/kernel:** trusted proxies, KERNEL_TRUSTED_PROXIES ([ab5d1af](https://github.com/gopcorn/kernel/commit/ab5d1af3d2154cd7c7c74a3e119165797688b64c))
* **kernel,client,proto:** admin workflows reach the engine of a features process; the kernel holds the locks of exclusive runners ([39ef622](https://github.com/gopcorn/kernel/commit/39ef622219ff237753d2e5708f082a2af766f37a))
* **kernel:** abuse controls: capped sign-in delay, production limit defaults, rate backend failure policy ([fa73d19](https://github.com/gopcorn/kernel/commit/fa73d19109323cc4da0f0b49ba97c1c9896541bb))
* **kernel:** production mode, admin token minimum, private socket from the start ([59f1047](https://github.com/gopcorn/kernel/commit/59f10470a32a00fec3d4812efe1870a5321d00dc))
* layered config, per-feature config and config compiled into the binary ([2e12995](https://github.com/gopcorn/kernel/commit/2e129952ae41890c4dcd2f7885c582d2cd75e43f))
* leave batteries out of the kernel binary (kernelctl build --without), temporal config in its own package ([9b9528c](https://github.com/gopcorn/kernel/commit/9b9528c0f1ad15fb0d17dacdc2f05ec0945a4b2a))
* MariaDB SQL isolation on by default, KERNEL_MARIADB_SQL=shared to opt out ([0e87707](https://github.com/gopcorn/kernel/commit/0e87707aeb42f659242d3abe0eac31834ebc28fa))
* pluggable authentication and authorization (auth phases 1-4) ([7c6ef2c](https://github.com/gopcorn/kernel/commit/7c6ef2cf3789ef2e56fed6a6d9d10023022cb9e6))
* production checks for the new sections, /admin/info, feature config in the catalog, docs ([88e021a](https://github.com/gopcorn/kernel/commit/88e021ae4e3c8984f8bc0ea54215d6f16e6366fb))
* Prometheus metrics beyond requests ([17e9838](https://github.com/gopcorn/kernel/commit/17e98383e91401ba05be481cd33c284db8b9b92d))
* RabbitMQ and Kafka brokers with outbox relay, retries and dead letters ([4f1ca0b](https://github.com/gopcorn/kernel/commit/4f1ca0b11a7492e47d7aebf99f2d2584779b1ff4))
* rate limits, circuit breakers, scoped admin tokens, audit log, health, Prometheus metrics and OpenTelemetry traces ([5964291](https://github.com/gopcorn/kernel/commit/5964291ed9d201edae304a41c9f638ac4771a43c))
* ready-made kernel serves SQL and typed-call gating, waits for all features, adds timeout settings ([12e43da](https://github.com/gopcorn/kernel/commit/12e43da48ba5633bfa6a8fb91fef5ff5eaf0faba))
* refuse a broker without an outbox unless KERNEL_EVENTS=at-most-once; set socket message limits ([f1ca4ad](https://github.com/gopcorn/kernel/commit/f1ca4ad5ba92b3f1a923f8656bf8b83705438c54))
* road to v1 (phases 1 to 5): security, compatibility, speed, admin UI, hardening ([9662a1c](https://github.com/gopcorn/kernel/commit/9662a1c374c7e23e4ba9753cbdd253bc17c0feeb))
* Runner, the supervised background work of a feature ([93a60f4](https://github.com/gopcorn/kernel/commit/93a60f436e80ee5f4ea0e7129806b423cfd26e15))
* security hardening phases 0-4 (production mode, abuse controls, data integrity, CI) ([1f7c5b5](https://github.com/gopcorn/kernel/commit/1f7c5b571f7e23d988a04c72e2949e9cbd81fa50))
* serve kernel log lines on GET /admin/logs ([ee5a850](https://github.com/gopcorn/kernel/commit/ee5a8509bf6345d0488583c5925ea05241e6c30e))
* shared rate limits through Redis, secrets from files with reload, chaos test and nightly job ([b6f19cf](https://github.com/gopcorn/kernel/commit/b6f19cf1fd04e9c23f3f1e1ee12da83f062cb5f2))
* sign-in providers from a config file (auth phase 2) ([e7d297f](https://github.com/gopcorn/kernel/commit/e7d297fa3256a1b86e2e6ac6a2a88760f3cc4380))
* SQLite and MongoDB storage, NATS JetStream and Redis/Valkey Streams brokers ([f5d257d](https://github.com/gopcorn/kernel/commit/f5d257de6c10f05eadeea07ebb74061abf373093))
* Temporal workflows and steps join the request's OpenTelemetry trace ([15026b5](https://github.com/gopcorn/kernel/commit/15026b5a442e04470bd7449e7f50752c69455198))
* Temporal workflows managed by the kernel ([96c0238](https://github.com/gopcorn/kernel/commit/96c023850cea6983a5370952bf1823da9144a848))
* tenants, rollouts, versions, admin UI, kernelctl CLI and a local dev stack ([58d50f2](https://github.com/gopcorn/kernel/commit/58d50f2321ff2cb9ac07e442489d72e9226be6f2))
* TLS with certificate reload, an admin listener and client certificates for it ([c7b9398](https://github.com/gopcorn/kernel/commit/c7b9398d98eba7a1041244d2d38def1939aeadb5))
* workflows in the sdk, the kernel and the features process ([6be1724](https://github.com/gopcorn/kernel/commit/6be1724dd80c1da513c20957d1313b0b577f1c47))


### Bug Fixes

* **cmd/kernel:** kernel -version shows the kernel module version after go install ([018d516](https://github.com/gopcorn/kernel/commit/018d516beedc9b5891fac980656fcb57612d0769))
* **cmd/kernel:** kernel -version shows the kernel module version after go install ([40f560e](https://github.com/gopcorn/kernel/commit/40f560e11dae6e897e467e394f8b217a0d3eb26f))
* **cmd/kernel:** require kernel v1.8.0 and release cmd/kernel ([#163](https://github.com/gopcorn/kernel/issues/163)) ([d829036](https://github.com/gopcorn/kernel/commit/d829036a40e79ca89f2bb1d0165036b7c51cc14c))
* **cmd/kernel:** show versions of remote features; require released modules ([a743211](https://github.com/gopcorn/kernel/commit/a7432110d6a1ce294198af8698553289785e051d))
* **kernel-bin:** protect sign-in headers and forward no headers between features ([ebbacc5](https://github.com/gopcorn/kernel/commit/ebbacc5f9c9bda8acfdea9929623fc125f71c420))
* require sdk and proto 1.1.0 in the modules that use the callback APIs ([ca6709a](https://github.com/gopcorn/kernel/commit/ca6709ab81d161db50a51ab1e50e9e4bedb70c34))
* require sdk and proto 1.1.0 in the modules that use the callback APIs ([595bc8d](https://github.com/gopcorn/kernel/commit/595bc8d261f270ab06e80f378cb7adc742638fb5))
* Validate errors, kernel install, remote versions, kernelctl formatting ([b199219](https://github.com/gopcorn/kernel/commit/b199219e1c7fa2682019fdb5d63d3851f3af2300))


### Performance Improvements

* long-lived streams for calls to a features process, writes in InTx without waiting ([94ec7a5](https://github.com/gopcorn/kernel/commit/94ec7a559080660bd63472b508a5e28fc544ce65))
* speed benchmarks, a budget file and a checker ([ba42738](https://github.com/gopcorn/kernel/commit/ba427386dfff2bfb9dba2b48fcbb6fffe48b4cf2))
