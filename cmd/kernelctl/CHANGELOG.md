# Changelog

## [1.8.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.7.0...cmd/kernelctl/v1.8.0) (2026-12-22)


### Features

* **cmd/kernelctl:** add admin-tokens.example.json to a new project ([#174](https://github.com/gopcorn/kernel/issues/174)) ([50902ec](https://github.com/gopcorn/kernel/commit/50902ec51b6641864820bb4a7adbc821f5798ce7))
* **cmd/kernelctl:** read the admin token from KERNELCTL_TOKEN ([#170](https://github.com/gopcorn/kernel/issues/170)) ([41a30a9](https://github.com/gopcorn/kernel/commit/41a30a950e29a9b141de022a8e1d86623fa91d9e))

## [1.7.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.6.0...cmd/kernelctl/v1.7.0) (2026-12-22)


### ⚠ BREAKING CHANGES

* **cmd/kernel:** remove KERNEL_ADMIN_TOKEN, read admin tokens from a file only ([#165](https://github.com/gopcorn/kernel/issues/165))

### Features

* **cmd/kernel:** remove KERNEL_ADMIN_TOKEN, read admin tokens from a file only ([#165](https://github.com/gopcorn/kernel/issues/165)) ([acb3903](https://github.com/gopcorn/kernel/commit/acb3903ee1db7a6b0c085f6f105da0167b33fa83))


### Documentation

* **cmd/kernelctl:** say which token kernelctl sends ([df68ccc](https://github.com/gopcorn/kernel/commit/df68ccce68a7841c1dd0e04d86c7c1db3c3c3e82))

## [1.6.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.5.0...cmd/kernelctl/v1.6.0) (2026-12-22)


### Features

* serve kernel log lines on GET /admin/logs ([ee5a850](https://github.com/gopcorn/kernel/commit/ee5a8509bf6345d0488583c5925ea05241e6c30e))

## [1.5.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.4.0...cmd/kernelctl/v1.5.0) (2026-12-20)


### ⚠ BREAKING CHANGES

* dashboard is now different

### Features

* dashboard is now different ([86ec422](https://github.com/gopcorn/kernel/commit/86ec4229956e69f2de871a57d50604063c8eac90))

## [1.4.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.3.0...cmd/kernelctl/v1.4.0) (2026-12-19)


### Features

* dashboard redesign, operation switch, alerts, call and failure views ([65209ff](https://github.com/gopcorn/kernel/commit/65209ffb4b2197a4eee5b06a8b34eb86190fd4ae))
* **kernelctl:** op on|off &lt;feature.operation&gt;, and show off operations in ops ([7dfc21d](https://github.com/gopcorn/kernel/commit/7dfc21df06f34b512bfe671e0786b3346300e766))

## [1.3.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.2.0...cmd/kernelctl/v1.3.0) (2026-12-18)


### Features

* **kernelctl:** dev restarts the features process when the code changes ([b8eb750](https://github.com/gopcorn/kernel/commit/b8eb7508ac87a948106bcafe06ab244dcb0fd339))
* **kernelctl:** dev restarts the features process when the code changes ([0f9b127](https://github.com/gopcorn/kernel/commit/0f9b1270ebcce47a9b55b83679017cab3fce4912))


### Bug Fixes

* **kernelctl:** take the first source snapshot before the watcher starts ([6d6a152](https://github.com/gopcorn/kernel/commit/6d6a15210f6147c8992506f688cb5109dca95dc5))

## [1.2.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.1.0...cmd/kernelctl/v1.2.0) (2026-12-18)


### Features

* admin workflows for features-process engines; kernel-held locks for exclusive runners ([d0538d0](https://github.com/gopcorn/kernel/commit/d0538d03cbb976170289e928421ddf63a51c9923))


### Bug Fixes

* **kernelctl:** require kernel 1.3.0 ([f95bdf1](https://github.com/gopcorn/kernel/commit/f95bdf1d78501953ae947e17e1f7bc64e3cc7e27))

## [1.1.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.0.1...cmd/kernelctl/v1.1.0) (2026-12-18)


### Features

* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* layered config, per-feature config and config compiled into the binary ([2e12995](https://github.com/gopcorn/kernel/commit/2e129952ae41890c4dcd2f7885c582d2cd75e43f))
* leave batteries out of the kernel binary (kernelctl build --without), temporal config in its own package ([9b9528c](https://github.com/gopcorn/kernel/commit/9b9528c0f1ad15fb0d17dacdc2f05ec0945a4b2a))
* Runner, the supervised background work of a feature ([93a60f4](https://github.com/gopcorn/kernel/commit/93a60f436e80ee5f4ea0e7129806b423cfd26e15))
* Temporal workflows managed by the kernel ([96c0238](https://github.com/gopcorn/kernel/commit/96c023850cea6983a5370952bf1823da9144a848))

## [1.0.1](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v1.0.0...cmd/kernelctl/v1.0.1) (2026-12-16)


### Bug Fixes

* require sdk and proto 1.1.0 in the modules that use the callback APIs ([ca6709a](https://github.com/gopcorn/kernel/commit/ca6709ab81d161db50a51ab1e50e9e4bedb70c34))
* require sdk and proto 1.1.0 in the modules that use the callback APIs ([595bc8d](https://github.com/gopcorn/kernel/commit/595bc8d261f270ab06e80f378cb7adc742638fb5))

## [1.0.0](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v0.1.4...cmd/kernelctl/v1.0.0) (2026-12-10)


### ⚠ BREAKING CHANGES

* kernel.Rule is now kernel.RateRule and RuleInfo is RateRuleInfo. WithAdminToken is removed: use WithAdminTokens(AdminToken{Name: "admin", Token: t, Scopes: []string{"*"}}). Kernel.TracingOn, InjectTrace, ExtractTrace and kernel.ForwardedRequest moved to Kernel.Bridge().

### Features

* API review for 1.0: RateRule, WithAdminTokens only, Kernel.Bridge for socket helpers ([4aa6026](https://github.com/gopcorn/kernel/commit/4aa602686ea86581837473f368b7234a1148d753))

## [0.1.4](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v0.1.3...cmd/kernelctl/v0.1.4) (2026-12-09)


### Features

* a features process can join a running kernel; kernelctl shows process and generation ([50b6b9a](https://github.com/gopcorn/kernel/commit/50b6b9a78d8a53002883b8b8e906617592f1a8a5))
* block an address after failed admin sign-ins, socket secret and user allow-list, fuzz tests, vulnerability and provenance checks in CI ([c9f14aa](https://github.com/gopcorn/kernel/commit/c9f14aa72931ac977ec93bee28a6547e76da038e))
* **cmd/kernelctl:** TLS settings for the admin client and --admin-addr for dev ([5d00d75](https://github.com/gopcorn/kernel/commit/5d00d75c36ad42acec9cf74190ed586f5802484e))
* refuse a broker without an outbox unless KERNEL_EVENTS=at-most-once; set socket message limits ([f1ca4ad](https://github.com/gopcorn/kernel/commit/f1ca4ad5ba92b3f1a923f8656bf8b83705438c54))
* road to v1 (phases 1 to 5): security, compatibility, speed, admin UI, hardening ([9662a1c](https://github.com/gopcorn/kernel/commit/9662a1c374c7e23e4ba9753cbdd253bc17c0feeb))

## [0.1.3](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v0.1.2...cmd/kernelctl/v0.1.3) (2026-12-09)


### Features

* **cmd/kernelctl:** features process is the default project layout; add dev command ([3b5e6f3](https://github.com/gopcorn/kernel/commit/3b5e6f3a5b226a79bff33217cab2017ff653c275))

## [0.1.2](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v0.1.1...cmd/kernelctl/v0.1.2) (2026-12-08)


### Bug Fixes

* **cmd/kernelctl:** format generated Go files ([fa2d548](https://github.com/gopcorn/kernel/commit/fa2d548226316b298797d0eaa7deea0364e3a167))
* Validate errors, kernel install, remote versions, kernelctl formatting ([b199219](https://github.com/gopcorn/kernel/commit/b199219e1c7fa2682019fdb5d63d3851f3af2300))

## [0.1.1](https://github.com/gopcorn/kernel/compare/cmd/kernelctl/v0.1.0...cmd/kernelctl/v0.1.1) (2026-12-08)


### Features

* **kernelctl:** add "kernelctl auth check" and load sign-in in new projects ([a5761fd](https://github.com/gopcorn/kernel/commit/a5761fd5da44ff6a080b745b9518c242bb24e4ca))
* **kernelctl:** add "kernelctl ops" to list access and required scopes ([bbbbd11](https://github.com/gopcorn/kernel/commit/bbbbd11d23f9f332f736e0a179a11ff52bc709b2))
* **kernelctl:** add "kernelctl policy show|reload" and a POLICY column in ops ([8052bd2](https://github.com/gopcorn/kernel/commit/8052bd2d567d27cbfa09ac021bb6b054e6cfa773))
* **kernelctl:** show guards in "kernelctl ops" ([df9cbf7](https://github.com/gopcorn/kernel/commit/df9cbf7ffeb771b664b1ad5b939475359f84af5b))
* pluggable authentication and authorization (auth phases 1-4) ([7c6ef2c](https://github.com/gopcorn/kernel/commit/7c6ef2cf3789ef2e56fed6a6d9d10023022cb9e6))
* sign-in providers from a config file (auth phase 2) ([e7d297f](https://github.com/gopcorn/kernel/commit/e7d297fa3256a1b86e2e6ac6a2a88760f3cc4380))


### Bug Fixes

* **kernelctl:** new projects protect sign-in headers ([1485465](https://github.com/gopcorn/kernel/commit/1485465562410806893f306c326898eca1147bd7))
* **kernelctl:** report the module version when installed with go install ([b98c979](https://github.com/gopcorn/kernel/commit/b98c9799c60d7dff6427140aaff91c4cd3f7263c))
* **kernelctl:** require the released kernel v0.1.2 ([47e8124](https://github.com/gopcorn/kernel/commit/47e81248ec6d64aa2408b15d6cda1fb81943f970))
* **kernelctl:** require the released kernel v0.1.2 ([3cec01e](https://github.com/gopcorn/kernel/commit/3cec01efa4ceb9a303d958652895ee225312ff50))

## 0.1.0 (2026-12-03)


### Features

* tenants, rollouts, versions, admin UI, kernelctl CLI and a local dev stack ([58d50f2](https://github.com/gopcorn/kernel/commit/58d50f2321ff2cb9ac07e442489d72e9226be6f2))
