# Changelog

## [0.10.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.9.0...v0.10.0) (2027-01-01)


### Features

* send headers for an access proxy in front of Vikunja ([#243](https://github.com/mikomiel/vikunja-agent-mcp/issues/243)) ([a219533](https://github.com/mikomiel/vikunja-agent-mcp/commit/a219533cf417eb0f0c0aeb02fa5bfd20dd719de0)), refs [#232](https://github.com/mikomiel/vikunja-agent-mcp/issues/232)
* **skill:** explain how to split, continue and close a large goal ([#250](https://github.com/mikomiel/vikunja-agent-mcp/issues/250)) ([53af88b](https://github.com/mikomiel/vikunja-agent-mcp/commit/53af88bb5b78ee9dbae474a9e6043a661b9ef6b1))
* warn when labels.allowed lacks a label that the server needs ([#228](https://github.com/mikomiel/vikunja-agent-mcp/issues/228)) ([ade0dc3](https://github.com/mikomiel/vikunja-agent-mcp/commit/ade0dc36c9046997d5a1b9d08b3e81dd006acaa6))


### Bug Fixes

* find a project that another call has just made ([#248](https://github.com/mikomiel/vikunja-agent-mcp/issues/248)) ([4076e18](https://github.com/mikomiel/vikunja-agent-mcp/commit/4076e18eeb5e74741f06e462da985d6ad4079115)), refs [#247](https://github.com/mikomiel/vikunja-agent-mcp/issues/247)
* name an unfilled token placeholder instead of sending it ([#230](https://github.com/mikomiel/vikunja-agent-mcp/issues/230)) ([ec93c02](https://github.com/mikomiel/vikunja-agent-mcp/commit/ec93c02eff2949e56a0288f8563a6db5dc402761))
* read files that Windows tools write ([#240](https://github.com/mikomiel/vikunja-agent-mcp/issues/240)) ([3770be7](https://github.com/mikomiel/vikunja-agent-mcp/commit/3770be76a24aca7e55d08a0dfd8c549056eb67f5)), refs [#234](https://github.com/mikomiel/vikunja-agent-mcp/issues/234)
* read the body of a request that is refused ([#253](https://github.com/mikomiel/vikunja-agent-mcp/issues/253)) ([ab36858](https://github.com/mikomiel/vikunja-agent-mcp/commit/ab3685803e3727569fbcfb41f632a2ae21111439))
* refuse a placeholder as the HTTP token and hide proxy passwords ([#254](https://github.com/mikomiel/vikunja-agent-mcp/issues/254)) ([cbe7a7d](https://github.com/mikomiel/vikunja-agent-mcp/commit/cbe7a7dabecf143c51d6dfe41d17e445261d9bf0))
* refuse a placeholder in the HTTP token file and end a stalled body early ([#257](https://github.com/mikomiel/vikunja-agent-mcp/issues/257)) ([f2aec0f](https://github.com/mikomiel/vikunja-agent-mcp/commit/f2aec0f6e975bf147000dff50ec9ad445f449dca)), refs [#251](https://github.com/mikomiel/vikunja-agent-mcp/issues/251)
* say in errors what an agent can send instead ([#231](https://github.com/mikomiel/vikunja-agent-mcp/issues/231)) ([1b8d96d](https://github.com/mikomiel/vikunja-agent-mcp/commit/1b8d96ddcc464d72552fc847492c1eb900ed4074))
* take the token of Vikunja 2.8.0 in doctor and /readyz ([#256](https://github.com/mikomiel/vikunja-agent-mcp/issues/256)) ([c9c2c10](https://github.com/mikomiel/vikunja-agent-mcp/commit/c9c2c10996a116f0129198e5a7d1693e6a9d1358))

## [0.9.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.8.1...v0.9.0) (2026-12-31)


### Features

* leave actor out of the tool definitions when there is nobody to choose ([#214](https://github.com/mikomiel/vikunja-agent-mcp/issues/214)) ([2a6ac07](https://github.com/mikomiel/vikunja-agent-mcp/commit/2a6ac072a06ae6cf2114d8915ae0823dcb94df67))
* read only the newest comments of a task ([#209](https://github.com/mikomiel/vikunja-agent-mcp/issues/209)) ([cf333e6](https://github.com/mikomiel/vikunja-agent-mcp/commit/cf333e6590762643b537b14b4df34979e3c21e4c))


### Bug Fixes

* count only closing lines that a reader of the pull request sees ([#218](https://github.com/mikomiel/vikunja-agent-mcp/issues/218)) ([c3ae97d](https://github.com/mikomiel/vikunja-agent-mcp/commit/c3ae97d815d7ed2ac784b9f3f5555b257d30a0b5))
* end a list of long comments when the call ends ([#219](https://github.com/mikomiel/vikunja-agent-mcp/issues/219)) ([9360e6c](https://github.com/mikomiel/vikunja-agent-mcp/commit/9360e6c2365b0dc05eacf981b92eb60d062e6026))
* keep control characters and tokens out of printed text ([#216](https://github.com/mikomiel/vikunja-agent-mcp/issues/216)) ([f4c50c4](https://github.com/mikomiel/vikunja-agent-mcp/commit/f4c50c4dbc02d2e40d07e7929d20df7522da1f13))
* read a number in the project settings only as an id ([#215](https://github.com/mikomiel/vikunja-agent-mcp/issues/215)) ([5136d6c](https://github.com/mikomiel/vikunja-agent-mcp/commit/5136d6cbd1b09ac5a3aef98d1bca01ab7d07adff))
* say the limits of a bug report before the call ([#210](https://github.com/mikomiel/vikunja-agent-mcp/issues/210)) ([ad4c10c](https://github.com/mikomiel/vikunja-agent-mcp/commit/ad4c10c8bef20782a436742779694f9c43a4de19))

## [0.8.1](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.8.0...v0.8.1) (2026-12-30)


### Bug Fixes

* refuse to guess the lane of a task when filters fill the lanes ([#201](https://github.com/mikomiel/vikunja-agent-mcp/issues/201)) ([91c78a0](https://github.com/mikomiel/vikunja-agent-mcp/commit/91c78a0907788a38351210428cf4afdc3ac88897))

## [0.8.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.7.1...v0.8.0) (2026-12-30)


### Features

* log the requests, reply size and argument names of each call ([#197](https://github.com/mikomiel/vikunja-agent-mcp/issues/197)) ([a6215af](https://github.com/mikomiel/vikunja-agent-mcp/commit/a6215af484d01a229b5361479ecafbfd943032b2))
* **skill:** explain how to write a bug report and link tasks ([#195](https://github.com/mikomiel/vikunja-agent-mcp/issues/195)) ([13414ba](https://github.com/mikomiel/vikunja-agent-mcp/commit/13414baa8012ffbb2c7250f1ee9281616ce552c1))
* **skill:** serve the skill as a guide with reference files ([#192](https://github.com/mikomiel/vikunja-agent-mcp/issues/192)) ([c2e5579](https://github.com/mikomiel/vikunja-agent-mcp/commit/c2e55799f5558e311148a21127abfc548c9f43f1))


### Bug Fixes

* say what to do when the address or the version of Vikunja is wrong ([#196](https://github.com/mikomiel/vikunja-agent-mcp/issues/196)) ([890c0c9](https://github.com/mikomiel/vikunja-agent-mcp/commit/890c0c97ffd02db0d9027216476c049a8812aa3f))

## [0.7.1](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.7.0...v0.7.1) (2026-12-30)


### Bug Fixes

* report partial close changes, surface rollback inspect errors, and expand migration inspect command ([#182](https://github.com/mikomiel/vikunja-agent-mcp/issues/182)) ([6e6b55f](https://github.com/mikomiel/vikunja-agent-mcp/commit/6e6b55fbb364867fff61d63195f5d054af8eda09))

## [0.7.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.6.0...v0.7.0) (2026-12-30)


### Features

* add check-config and check-update CLI commands ([#152](https://github.com/mikomiel/vikunja-agent-mcp/issues/152)) ([f7907e7](https://github.com/mikomiel/vikunja-agent-mcp/commit/f7907e75a2bef37f8a2e890300bdce3f4d263970))
* add close CLI command for CI ([#165](https://github.com/mikomiel/vikunja-agent-mcp/issues/165)) ([1d83981](https://github.com/mikomiel/vikunja-agent-mcp/commit/1d8398135031fe8f36d7f6f3e5ffa41d459814fb))
* add compact read option for task details, comments, and duplicate search ([#170](https://github.com/mikomiel/vikunja-agent-mcp/issues/170)) ([c478c58](https://github.com/mikomiel/vikunja-agent-mcp/commit/c478c586f0ad0b30a2875321d9b1e9618dedc04b))
* add doctor CLI command ([#160](https://github.com/mikomiel/vikunja-agent-mcp/issues/160)) ([757bf80](https://github.com/mikomiel/vikunja-agent-mcp/commit/757bf80a32e2529f5de3a068184333c21eaacdbe))
* add optional actor attribution for comments and descriptions ([#171](https://github.com/mikomiel/vikunja-agent-mcp/issues/171)) ([668a344](https://github.com/mikomiel/vikunja-agent-mcp/commit/668a344aa7ab264b38c18fba86bde9fe864249d4))
* add optional board closing rules ([#153](https://github.com/mikomiel/vikunja-agent-mcp/issues/153)) ([ed1d2a8](https://github.com/mikomiel/vikunja-agent-mcp/commit/ed1d2a854844eff47bd70cc0ee6fcc5adec4edb7))
* add ready CLI command ([#159](https://github.com/mikomiel/vikunja-agent-mcp/issues/159)) ([a686264](https://github.com/mikomiel/vikunja-agent-mcp/commit/a686264cbbf14b64915ba52dcfcd36a61be21447))
* add verified container updater and Quadlet unit ([#169](https://github.com/mikomiel/vikunja-agent-mcp/issues/169)) ([7d17d02](https://github.com/mikomiel/vikunja-agent-mcp/commit/7d17d02a7191d46a984fd123b26370a10e9f990b))
* explain environment-variable settings in --help ([#166](https://github.com/mikomiel/vikunja-agent-mcp/issues/166)) ([2e1974c](https://github.com/mikomiel/vikunja-agent-mcp/commit/2e1974cd99f11fa1d129457580d8936318a3d9ab))


### Bug Fixes

* **close:** reject unset --from-body-env variable with exit code 2 ([#177](https://github.com/mikomiel/vikunja-agent-mcp/issues/177)) ([b052fb6](https://github.com/mikomiel/vikunja-agent-mcp/commit/b052fb626d2fceacf33ba4f5a58c4ff721e8fdbd))
* resolve the bot account in vikunja_assign when users/search omits bots ([#158](https://github.com/mikomiel/vikunja-agent-mcp/issues/158)) ([f85cb83](https://github.com/mikomiel/vikunja-agent-mcp/commit/f85cb830621bd47c39ec9d2fdb8dd169c4c9705e))
* **richtext:** alternate nested empty list markers to avoid thematic breaks ([#176](https://github.com/mikomiel/vikunja-agent-mcp/issues/176)) ([6d15b5a](https://github.com/mikomiel/vikunja-agent-mcp/commit/6d15b5ad19b2f20d94d43bcddcf02fb20025e85d))
* **tools:** escape underscores in PR comment lines across tools ([#178](https://github.com/mikomiel/vikunja-agent-mcp/issues/178)) ([bd257ff](https://github.com/mikomiel/vikunja-agent-mcp/commit/bd257ffe99252265a1f898ca3b24ef2557f2191b))

## [0.6.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.5.0...v0.6.0) (2026-12-28)


### ⚠ BREAKING CHANGES

* Vikunja 2.7.1 is no longer supported. Upgrade to Vikunja 2.8.0 or later.

### Features

* ask a person with vikunja_comment kind=question ([#143](https://github.com/mikomiel/vikunja-agent-mcp/issues/143)) ([56b1856](https://github.com/mikomiel/vikunja-agent-mcp/commit/56b18566e9b1ce9c6f7899d1209435ed7db33f84))
* hand work over and continue it with one read ([#136](https://github.com/mikomiel/vikunja-agent-mcp/issues/136)) ([b6e44da](https://github.com/mikomiel/vikunja-agent-mcp/commit/b6e44da712ecf0b21c1435b9441ddcf5adc0d365))
* recognise waiting tasks and show open questions ([#142](https://github.com/mikomiel/vikunja-agent-mcp/issues/142)) ([36ee67b](https://github.com/mikomiel/vikunja-agent-mcp/commit/36ee67b0e99b164672054ba7dff1330ee5a4e80c))
* require Vikunja 2.8.0 or later ([#137](https://github.com/mikomiel/vikunja-agent-mcp/issues/137)) ([7d4b759](https://github.com/mikomiel/vikunja-agent-mcp/commit/7d4b7598c9e018a9bca6fba35ebfaf257dd42650))
* show who has a task, from its claim comments ([#138](https://github.com/mikomiel/vikunja-agent-mcp/issues/138)) ([eadddbf](https://github.com/mikomiel/vikunja-agent-mcp/commit/eadddbf4234d61e71045a32979127b2d4dc76fbe))
* vikunja_claim_task takes a task and gives it back ([#139](https://github.com/mikomiel/vikunja-agent-mcp/issues/139)) ([c1fe51c](https://github.com/mikomiel/vikunja-agent-mcp/commit/c1fe51ca93e6cb8366045b780a96b4ee3cf9a94e))
* vikunja_claim_task takes over a quiet claim on request ([#140](https://github.com/mikomiel/vikunja-agent-mcp/issues/140)) ([3b98d37](https://github.com/mikomiel/vikunja-agent-mcp/commit/3b98d37a123f999b161d474b77de138a50ede1b8))


### Bug Fixes

* recover comments missed by unstable PostgreSQL tie pagination ([#141](https://github.com/mikomiel/vikunja-agent-mcp/issues/141)) ([bfa6ce3](https://github.com/mikomiel/vikunja-agent-mcp/commit/bfa6ce3ed330b42c6458d0561315273426697289))
* recover timestamp ties and order imported comments in vikunja_list_comments ([#151](https://github.com/mikomiel/vikunja-agent-mcp/issues/151)) ([8a4f8bf](https://github.com/mikomiel/vikunja-agent-mcp/commit/8a4f8bf6383ba41a8120dd46e7dee4cb98ac5275))
* say that the skill is a resource and not a file ([#123](https://github.com/mikomiel/vikunja-agent-mcp/issues/123)) ([beffc87](https://github.com/mikomiel/vikunja-agent-mcp/commit/beffc87e5adff5f288c9408d122d1c2c24381ae8)), refs [#103](https://github.com/mikomiel/vikunja-agent-mcp/issues/103)

## [0.5.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.4.0...v0.5.0) (2026-12-26)


### Features

* accept a task number such as [#21](https://github.com/mikomiel/vikunja-agent-mcp/issues/21) when only one project counts ([#114](https://github.com/mikomiel/vikunja-agent-mcp/issues/114)) ([dcf00e3](https://github.com/mikomiel/vikunja-agent-mcp/commit/dcf00e31693f1d43ce2f2831b4f32cbd1a67146f)), closes [#102](https://github.com/mikomiel/vikunja-agent-mcp/issues/102)
* accept the host names of a reverse proxy and log refused HTTP requests ([#116](https://github.com/mikomiel/vikunja-agent-mcp/issues/116)) ([1531889](https://github.com/mikomiel/vikunja-agent-mcp/commit/1531889c17586b00268ffc85a647829661344b94)), closes [#95](https://github.com/mikomiel/vikunja-agent-mcp/issues/95)
* accept times with a unit and refuse an API address in VIKUNJA_URL ([#113](https://github.com/mikomiel/vikunja-agent-mcp/issues/113)) ([796849e](https://github.com/mikomiel/vikunja-agent-mcp/commit/796849e741b8a49a68a9b8e67e7410433e8d5467)), closes [#96](https://github.com/mikomiel/vikunja-agent-mcp/issues/96)
* change up to 25 tasks in one call of vikunja_update_task ([#117](https://github.com/mikomiel/vikunja-agent-mcp/issues/117)) ([e3b7733](https://github.com/mikomiel/vikunja-agent-mcp/commit/e3b7733397baaca98062d89139c9f3b5e66dfc0d)), closes [#101](https://github.com/mikomiel/vikunja-agent-mcp/issues/101)
* trust a private certificate authority and retry rate-limited reads ([#110](https://github.com/mikomiel/vikunja-agent-mcp/issues/110)) ([5c322ff](https://github.com/mikomiel/vikunja-agent-mcp/commit/5c322ff6a66e8ea5e6c9d2ab12fc7d98591dfd62)), closes [#94](https://github.com/mikomiel/vikunja-agent-mcp/issues/94) [#100](https://github.com/mikomiel/vikunja-agent-mcp/issues/100)


### Performance Improvements

* read a task once per write and speed up the duplicate search ([#112](https://github.com/mikomiel/vikunja-agent-mcp/issues/112)) ([963bef8](https://github.com/mikomiel/vikunja-agent-mcp/commit/963bef8ba3d805c8580292bd559b4eca2accfa26)), closes [#99](https://github.com/mikomiel/vikunja-agent-mcp/issues/99) [#98](https://github.com/mikomiel/vikunja-agent-mcp/issues/98)

## [0.4.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.3.1...v0.4.0) (2026-12-26)


### Features

* add a read-only tool mode ([#106](https://github.com/mikomiel/vikunja-agent-mcp/issues/106)) ([2914b1d](https://github.com/mikomiel/vikunja-agent-mcp/commit/2914b1d1da2e5626618eadcf6d89929b1e868e1c)), closes [#97](https://github.com/mikomiel/vikunja-agent-mcp/issues/97)
* offer the server and the skill as a Claude Code plugin ([#84](https://github.com/mikomiel/vikunja-agent-mcp/issues/84)) ([89c2fb6](https://github.com/mikomiel/vikunja-agent-mcp/commit/89c2fb699a88decfde6137c8617f0d459f0e61bf))
* publish a container image and an MCP registry entry ([#93](https://github.com/mikomiel/vikunja-agent-mcp/issues/93)) ([43ddc9a](https://github.com/mikomiel/vikunja-agent-mcp/commit/43ddc9aa939dd4dd6a96d357c6dc540c17733d58))
* publish wheels for Windows ([#80](https://github.com/mikomiel/vikunja-agent-mcp/issues/80)) ([d3b9ffe](https://github.com/mikomiel/vikunja-agent-mcp/commit/d3b9ffe7483ee55473e6ff0c15120126ceb78edf))

## [0.3.1](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.3.0...v0.3.1) (2026-12-25)


### Bug Fixes

* put the instructions of the config file where every client reads them ([#76](https://github.com/mikomiel/vikunja-agent-mcp/issues/76)) ([bbfeb5b](https://github.com/mikomiel/vikunja-agent-mcp/commit/bbfeb5b794ff97582ed74b8638ce7c705315925b)), closes [#75](https://github.com/mikomiel/vikunja-agent-mcp/issues/75)

## [0.3.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.2.0...v0.3.0) (2026-12-25)


### Features

* answer a write without empty fields ([#70](https://github.com/mikomiel/vikunja-agent-mcp/issues/70)) ([7ea09f9](https://github.com/mikomiel/vikunja-agent-mcp/commit/7ea09f9cc4863ace6437e7d93e8425f7466d9126))
* file a finding that nobody has confirmed as an assessment ([#72](https://github.com/mikomiel/vikunja-agent-mcp/issues/72)) ([4b0ad3f](https://github.com/mikomiel/vikunja-agent-mcp/commit/4b0ad3fe0227e7523b10b0eb8a2325ae91fd4ac1))
* keep the tool definitions below 15,000 characters ([#66](https://github.com/mikomiel/vikunja-agent-mcp/issues/66)) ([0021e4b](https://github.com/mikomiel/vikunja-agent-mcp/commit/0021e4b507f7c5b81e5a7563ef046bd2c5a5e7e3))
* list the bugs that are ready by default, and show what blocks a row ([#69](https://github.com/mikomiel/vikunja-agent-mcp/issues/69)) ([2036d01](https://github.com/mikomiel/vikunja-agent-mcp/commit/2036d01428640231369fe1a414c3b7807aec21ca))
* say in a field what became of a failed write ([#73](https://github.com/mikomiel/vikunja-agent-mcp/issues/73)) ([841b1e4](https://github.com/mikomiel/vikunja-agent-mcp/commit/841b1e45886f2cb5cb4942b0ded00631b5010982)), closes [#64](https://github.com/mikomiel/vikunja-agent-mcp/issues/64)
* serve a skill for filing and triaging issues as an MCP resource ([#74](https://github.com/mikomiel/vikunja-agent-mcp/issues/74)) ([f2bbeee](https://github.com/mikomiel/vikunja-agent-mcp/commit/f2bbeee607a60bbce089042e05eeaa4b48854d71))


### Performance Improvements

* read labels and views once in a tool call ([#65](https://github.com/mikomiel/vikunja-agent-mcp/issues/65)) ([424c0bf](https://github.com/mikomiel/vikunja-agent-mcp/commit/424c0bf0d1f7a72397eed5434b310330fffae687))
* read up to four pages of a list at the same time ([#67](https://github.com/mikomiel/vikunja-agent-mcp/issues/67)) ([4c5b195](https://github.com/mikomiel/vikunja-agent-mcp/commit/4c5b1950fdae77449a588a41c04271e48865b785))
* stop the search for duplicates in time and answer with what it has ([#71](https://github.com/mikomiel/vikunja-agent-mcp/issues/71)) ([954f30b](https://github.com/mikomiel/vikunja-agent-mcp/commit/954f30b2ade560914560bba0cb12e96f31689fdf))

## [0.2.0](https://github.com/mikomiel/vikunja-agent-mcp/compare/v0.1.0...v0.2.0) (2026-12-25)


### Features

* add health and readiness routes and log failures by who has to act ([#58](https://github.com/mikomiel/vikunja-agent-mcp/issues/58)) ([af79dee](https://github.com/mikomiel/vikunja-agent-mcp/commit/af79dee6b812e81eda1e81016574e94f4f540a68)), closes [#43](https://github.com/mikomiel/vikunja-agent-mcp/issues/43) [#44](https://github.com/mikomiel/vikunja-agent-mcp/issues/44)
* refuse a task update when the task changed since it was read ([#59](https://github.com/mikomiel/vikunja-agent-mcp/issues/59)) ([27656fe](https://github.com/mikomiel/vikunja-agent-mcp/commit/27656feab6ca91b6b74ca7e36a89b54d729e69eb))


### Bug Fixes

* take no other account, and find a project by id on long lists ([#63](https://github.com/mikomiel/vikunja-agent-mcp/issues/63)) ([e638fd5](https://github.com/mikomiel/vikunja-agent-mcp/commit/e638fd52dc11f7d3841cc4d4af7e66a8631269ad)), closes [#36](https://github.com/mikomiel/vikunja-agent-mcp/issues/36) [#47](https://github.com/mikomiel/vikunja-agent-mcp/issues/47)

## 0.1.0 (2026-12-24)


### ⚠ BREAKING CHANGES

* replace the Python skeleton with a Go one ([#22](https://github.com/mikomiel/vikunja-agent-mcp/issues/22))

### Features

* add rich text and value rules in Go ([#24](https://github.com/mikomiel/vikunja-agent-mcp/issues/24)) ([348fd57](https://github.com/mikomiel/vikunja-agent-mcp/commit/348fd578a727a6a31453c53133a9aa868cb7b479))
* add the admin tools and run all contract cases in CI ([#38](https://github.com/mikomiel/vikunja-agent-mcp/issues/38)) ([187ec99](https://github.com/mikomiel/vikunja-agent-mcp/commit/187ec99833cedc94c26b923612e1c4666e869eb7))
* add the client for the Vikunja API ([#23](https://github.com/mikomiel/vikunja-agent-mcp/issues/23)) ([6430696](https://github.com/mikomiel/vikunja-agent-mcp/commit/6430696e5e8fd9027cdf93529c14fa342e7b56aa))
* add the package skeleton and its checks ([#15](https://github.com/mikomiel/vikunja-agent-mcp/issues/15)) ([06c98d5](https://github.com/mikomiel/vikunja-agent-mcp/commit/06c98d5c446b0d6246b945a9a9e528bcd23a95bf))
* add the settings, the board rules and the tool arguments ([#28](https://github.com/mikomiel/vikunja-agent-mcp/issues/28)) ([7cd8912](https://github.com/mikomiel/vikunja-agent-mcp/commit/7cd8912a9cbc95e499c93a3fa23b46f8c844fbec))
* add the tools for lanes, labels, comments and task links ([#35](https://github.com/mikomiel/vikunja-agent-mcp/issues/35)) ([1d89cba](https://github.com/mikomiel/vikunja-agent-mcp/commit/1d89cbaf71e6e5a9469a80ae089820ac9cfaa613))
* add the tools that read tasks ([#30](https://github.com/mikomiel/vikunja-agent-mcp/issues/30)) ([2616c43](https://github.com/mikomiel/vikunja-agent-mcp/commit/2616c438f6ab59c4e34a7663d3028366a347aff2))
* add vikunja_create_task and vikunja_update_task ([#31](https://github.com/mikomiel/vikunja-agent-mcp/issues/31)) ([7c330b3](https://github.com/mikomiel/vikunja-agent-mcp/commit/7c330b3fdfc9d630cb0b8952b3ac91474b474ebf))
* complete, check, delete and assign tasks ([#32](https://github.com/mikomiel/vikunja-agent-mcp/issues/32)) ([117486b](https://github.com/mikomiel/vikunja-agent-mcp/commit/117486bd31d93a9e0a3546de24fafdfbf6e9841c))
* list, file and resolve bugs ([#33](https://github.com/mikomiel/vikunja-agent-mcp/issues/33)) ([e836a88](https://github.com/mikomiel/vikunja-agent-mcp/commit/e836a88fdb6822fd41ee957628c0488ae04357e8))
* replace the Python skeleton with a Go one ([#22](https://github.com/mikomiel/vikunja-agent-mcp/issues/22)) ([598536f](https://github.com/mikomiel/vikunja-agent-mcp/commit/598536f2d395af09f1051a23fa7d5a744f4ab668))
* search open bugs by the words of a title ([#34](https://github.com/mikomiel/vikunja-agent-mcp/issues/34)) ([6d78fc1](https://github.com/mikomiel/vikunja-agent-mcp/commit/6d78fc1dbfdf21ae31da551949dc58677ab6dc5f))
* serve MCP over HTTP ([#37](https://github.com/mikomiel/vikunja-agent-mcp/issues/37)) ([9c75d0d](https://github.com/mikomiel/vikunja-agent-mcp/commit/9c75d0d53c2f9f4f5b2e0c919c5363fc7ca2dd4e))
* serve vikunja_whoami and vikunja_list_projects ([#29](https://github.com/mikomiel/vikunja-agent-mcp/issues/29)) ([ba64f9d](https://github.com/mikomiel/vikunja-agent-mcp/commit/ba64f9d61cba4e85f807f8958a21cd56d4795b40))
* take each token from a file as well as from the environment ([#41](https://github.com/mikomiel/vikunja-agent-mcp/issues/41)) ([65493d5](https://github.com/mikomiel/vikunja-agent-mcp/commit/65493d5a1c7f0d380c689dda99313e17dd30147b))


### Bug Fixes

* bound the conversion of task text and keep the text exact ([#54](https://github.com/mikomiel/vikunja-agent-mcp/issues/54)) ([6229f0c](https://github.com/mikomiel/vikunja-agent-mcp/commit/6229f0c1d467e5a47a65aab496f4bfe78d79344c))
* correct tool results and errors that could mislead an agent ([#52](https://github.com/mikomiel/vikunja-agent-mcp/issues/52)) ([55b0271](https://github.com/mikomiel/vikunja-agent-mcp/commit/55b0271f104405e6f26879dcd3314ecfa7f38429))
* keep a date on its day across a skipped midnight, and read self-closed tags ([#27](https://github.com/mikomiel/vikunja-agent-mcp/issues/27)) ([e1b82c5](https://github.com/mikomiel/vikunja-agent-mcp/commit/e1b82c53c3d7da9962eacd8887a819f4e33d7765))
* refuse blank limits at the start and read names and values correctly ([#53](https://github.com/mikomiel/vikunja-agent-mcp/issues/53)) ([b502522](https://github.com/mikomiel/vikunja-agent-mcp/commit/b5025227152a913bfdac7e544203a0161ba8f5b3))
* say what a pin gives lane and what updated cannot see ([#40](https://github.com/mikomiel/vikunja-agent-mcp/issues/40)) ([bc391be](https://github.com/mikomiel/vikunja-agent-mcp/commit/bc391be068bf73d214a8a81ff6ee8b449dd471fe))
