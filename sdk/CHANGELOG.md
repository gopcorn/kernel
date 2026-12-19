# Changelog

## [1.4.0](https://github.com/gopcorn/kernel/compare/sdk/v1.3.0...sdk/v1.4.0) (2026-12-19)


### Features

* sdk.InSQL and a startup check for SQL migrations without SQL ([9aa9cf6](https://github.com/gopcorn/kernel/commit/9aa9cf6c0338aee52dd835082e4bf21c1ab760b5))
* **sdk:** InSQL runs a function in a transaction that can run SQL ([1db13d2](https://github.com/gopcorn/kernel/commit/1db13d2063b65160313eb34d43890f8c80dc98bc))

## [1.3.0](https://github.com/gopcorn/kernel/compare/sdk/v1.2.0...sdk/v1.3.0) (2026-12-18)


### Features

* **sdk:** StatusError derives the error code from the HTTP status ([a704e21](https://github.com/gopcorn/kernel/commit/a704e2150809742e4c404085d70f51569c1c9cc0))
* **sdk:** StatusError derives the error code from the HTTP status ([5a6ddcb](https://github.com/gopcorn/kernel/commit/5a6ddcb35fdad592527b1586c0f1a35570f40330))

## [1.2.0](https://github.com/gopcorn/kernel/compare/sdk/v1.1.0...sdk/v1.2.0) (2026-12-18)


### Features

* config file, logs, metrics, runners, workflows, exclusive runners, leaner builds ([b783db5](https://github.com/gopcorn/kernel/commit/b783db50e2779ff704bcea4d640aad277ba04073))
* exclusive runners, one kernel instance at a time through a Postgres, Redis or in-process lock ([aacad92](https://github.com/gopcorn/kernel/commit/aacad92c90b5d0f8b386bb730f69f87d67a9147a))
* layered config, per-feature config and config compiled into the binary ([2e12995](https://github.com/gopcorn/kernel/commit/2e129952ae41890c4dcd2f7885c582d2cd75e43f))
* Runner, the supervised background work of a feature ([93a60f4](https://github.com/gopcorn/kernel/commit/93a60f436e80ee5f4ea0e7129806b423cfd26e15))
* workflows in the sdk, the kernel and the features process ([6be1724](https://github.com/gopcorn/kernel/commit/6be1724dd80c1da513c20957d1313b0b577f1c47))

## [1.1.0](https://github.com/gopcorn/kernel/compare/sdk/v1.0.0...sdk/v1.1.0) (2026-12-15)


### Features

* authenticated callbacks: signed callback URLs, one-time use, Op.Callback ([5b0be12](https://github.com/gopcorn/kernel/commit/5b0be12056800a08b1ab345ceda25ea39c39db39))
* data integrity and isolation: MariaDB outbox, derived passwords, sdk.Once ([b6ba1fb](https://github.com/gopcorn/kernel/commit/b6ba1fb3285f2b963efcec346747ee5856635231))
* **sdk:** Gated and GatedErr functions for the guarded wrapper of a typed service ([a57fbf7](https://github.com/gopcorn/kernel/commit/a57fbf7421b4604455134a239f74f16cbb6b4f8e))
* security hardening phases 0-4 (production mode, abuse controls, data integrity, CI) ([1f7c5b5](https://github.com/gopcorn/kernel/commit/1f7c5b571f7e23d988a04c72e2949e9cbd81fa50))
* traffic graph on the dashboard, sdk Gated functions ([b1e9421](https://github.com/gopcorn/kernel/commit/b1e942153e08072a76a773cc881477f2fa4f18cd))

## [1.0.0](https://github.com/gopcorn/kernel/compare/sdk/v0.1.6...sdk/v1.0.0) (2026-12-10)


### Bug Fixes

* mark the API as stable from 1.0.0 ([5df5278](https://github.com/gopcorn/kernel/commit/5df527865ddf55731e2c44cf8dd932db3d776bc8))
* **sdk:** format the package comment ([da96fa9](https://github.com/gopcorn/kernel/commit/da96fa9d53cd1e023730817df4400b0d3d24f646))
* **sdk:** the API is stable from 1.0.0 ([e7b58e1](https://github.com/gopcorn/kernel/commit/e7b58e1beb6fea8b4da5176f6eb300ea0b8f334e))

## [0.1.6](https://github.com/gopcorn/kernel/compare/sdk/v0.1.5...sdk/v0.1.6) (2026-12-09)


### Features

* block an address after failed admin sign-ins, socket secret and user allow-list, fuzz tests, vulnerability and provenance checks in CI ([c9f14aa](https://github.com/gopcorn/kernel/commit/c9f14aa72931ac977ec93bee28a6547e76da038e))
* road to v1 (phases 1 to 5): security, compatibility, speed, admin UI, hardening ([9662a1c](https://github.com/gopcorn/kernel/commit/9662a1c374c7e23e4ba9753cbdd253bc17c0feeb))

## [0.1.5](https://github.com/gopcorn/kernel/compare/sdk/v0.1.4...sdk/v0.1.5) (2026-12-09)


### Features

* **sdk:** add ColumnRows and document sdk.ErrNotFound for SQL rows ([5f3f3e3](https://github.com/gopcorn/kernel/commit/5f3f3e3003c4539be88223090605993449a323cf))

## [0.1.4](https://github.com/gopcorn/kernel/compare/sdk/v0.1.3...sdk/v0.1.4) (2026-12-08)


### Bug Fixes

* **sdk:** keep the status of an sdk.Err from Validate ([4519aba](https://github.com/gopcorn/kernel/commit/4519aba04181ec6b13303d4a1452c0972b3a0936))
* Validate errors, kernel install, remote versions, kernelctl formatting ([b199219](https://github.com/gopcorn/kernel/commit/b199219e1c7fa2682019fdb5d63d3851f3af2300))

## [0.1.3](https://github.com/gopcorn/kernel/compare/sdk/v0.1.2...sdk/v0.1.3) (2026-12-08)


### Features

* pluggable authentication and authorization (auth phases 1-4) ([7c6ef2c](https://github.com/gopcorn/kernel/commit/7c6ef2cf3789ef2e56fed6a6d9d10023022cb9e6))
* **sdk:** add request headers and guards to operations ([1e1ce12](https://github.com/gopcorn/kernel/commit/1e1ce12452592c688bccb9e9733a0fbbe72a6507))
* **sdk:** add scopes to Caller and Requires to Op ([b48cede](https://github.com/gopcorn/kernel/commit/b48cede300743160445932309abb7709676cf1a1))


### Bug Fixes

* **sdk:** keep guard secrets and other guards' headers out of feature code ([bd384f5](https://github.com/gopcorn/kernel/commit/bd384f5ffbd65f3d28d1e420dd66a07df19f7433))

## [0.1.2](https://github.com/gopcorn/kernel/compare/sdk/v0.1.1...sdk/v0.1.2) (2026-12-03)


### Features

* tenants, rollouts, versions, admin UI, kernelctl CLI and a local dev stack ([58d50f2](https://github.com/gopcorn/kernel/commit/58d50f2321ff2cb9ac07e442489d72e9226be6f2))

## [0.1.1](https://github.com/gopcorn/kernel/compare/sdk/v0.1.0...sdk/v0.1.1) (2026-12-02)


### Features

* add initial sdk implementation ([4323fff](https://github.com/gopcorn/kernel/commit/4323fff991c79b7d96c49151e255b18740a0cb97))
* first complete version ([5e86009](https://github.com/gopcorn/kernel/commit/5e86009dc69be0949462482bef791dcc56181d75))
* kernel phases 3 to 13 ([854f4f1](https://github.com/gopcorn/kernel/commit/854f4f1cea5263ddfc16db852607e831a96fbd14))

## 0.1.0 (2026-11-27)


### Features

* **sdk:** add contract types ([52ef6e7](https://github.com/gopcorn/kernel/commit/52ef6e7a79435d339574d140e456426ef4691bba))
* **sdk:** added comment ([dab98ea](https://github.com/gopcorn/kernel/commit/dab98ea6a152a912eadcc724c7630911c6bdc502))
* **sdk:** revert feat test ([ae9cccb](https://github.com/gopcorn/kernel/commit/ae9cccb8363bb7639efa1670e3227f9cccd06a4e))
* **sdk:** revert feat test ([6a03338](https://github.com/gopcorn/kernel/commit/6a03338dc27f74d380e949bd37fe5cf1c2c30af9))
* **sdk:** revert feat test ([f9cbdc8](https://github.com/gopcorn/kernel/commit/f9cbdc8f34fb025e95dfb6071fa30086ee86675e))
