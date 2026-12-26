# Changelog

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
