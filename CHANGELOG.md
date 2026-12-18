# Changelog

## [0.44.0](https://github.com/defenseunicorns/uds-cli/compare/v0.43.0...v0.44.0) (2026-12-18)


### Features

* add uds package mod diff ([#1626](https://github.com/defenseunicorns/uds-cli/issues/1626)) ([cdbf90e](https://github.com/defenseunicorns/uds-cli/commit/cdbf90e05e98ce0393500347bb0f8e56becd97c3))
* **next:** bundle lint command ([#1646](https://github.com/defenseunicorns/uds-cli/issues/1646)) ([8f73e13](https://github.com/defenseunicorns/uds-cli/commit/8f73e135fe83c23a5102f2a7ca0717abb42bebc9))
* support locals in bundle defaults and config ([#1652](https://github.com/defenseunicorns/uds-cli/issues/1652)) ([bc7f142](https://github.com/defenseunicorns/uds-cli/commit/bc7f1420d36671d98f9a4747fdcb586323e6bbd2))


### Bug Fixes

* **CLI-415:** resolve file() from the config directory ([#1662](https://github.com/defenseunicorns/uds-cli/issues/1662)) ([b30fb51](https://github.com/defenseunicorns/uds-cli/commit/b30fb517bf63f7f7f74e79bfb951c63e1210519b))
* file paths detected as oci references ([#1657](https://github.com/defenseunicorns/uds-cli/issues/1657)) ([a11a128](https://github.com/defenseunicorns/uds-cli/commit/a11a1280ea49e3133a7c50a0e3c8d94134dc0804))
* show redacted package deployment errors in CLI Next ([#1661](https://github.com/defenseunicorns/uds-cli/issues/1661)) ([3cb418f](https://github.com/defenseunicorns/uds-cli/commit/3cb418f882c6b21f7963cfb3d9fefa631ecd600c))


### Miscellaneous

* **deps:** update application-deps ([#1666](https://github.com/defenseunicorns/uds-cli/issues/1666)) ([5ea6180](https://github.com/defenseunicorns/uds-cli/commit/5ea61804f668ddfed07f86293a2bfc3089917f76))
* **deps:** update application-deps ([#1676](https://github.com/defenseunicorns/uds-cli/issues/1676)) ([a986d3e](https://github.com/defenseunicorns/uds-cli/commit/a986d3e863fd4b01be967ba0626dafd0489440fe))
* **deps:** update module github.com/docker/docker-credential-helpers to v0.9.14 ([#1667](https://github.com/defenseunicorns/uds-cli/issues/1667)) ([e371461](https://github.com/defenseunicorns/uds-cli/commit/e371461348a5fdb935dfb03b7ef6145e3d89f213))
* **deps:** update support dependencies to v1.35.1 ([#1679](https://github.com/defenseunicorns/uds-cli/issues/1679)) ([0263bb7](https://github.com/defenseunicorns/uds-cli/commit/0263bb7fe65438b6ef9056ec34e30d3698ed1d9b))
* **deps:** update support dependencies to v2026.12.12 ([#1680](https://github.com/defenseunicorns/uds-cli/issues/1680)) ([77510cf](https://github.com/defenseunicorns/uds-cli/commit/77510cfd8af451fde9b53d8c70a783f824a56457))
* **deps:** update support-deps ([#1654](https://github.com/defenseunicorns/uds-cli/issues/1654)) ([28f27cf](https://github.com/defenseunicorns/uds-cli/commit/28f27cff125bd203130f16cc75259dfa9b6ae699))
* **deps:** update support-deps ([#1659](https://github.com/defenseunicorns/uds-cli/issues/1659)) ([0c56a08](https://github.com/defenseunicorns/uds-cli/commit/0c56a08427886916f2e855a0734033eb1d1a3b6c))
* **deps:** update support-deps ([#1665](https://github.com/defenseunicorns/uds-cli/issues/1665)) ([76e4c82](https://github.com/defenseunicorns/uds-cli/commit/76e4c82475b7eccec0d37576537320f929e52b48))
* **deps:** update support-deps ([#1677](https://github.com/defenseunicorns/uds-cli/issues/1677)) ([d663d2a](https://github.com/defenseunicorns/uds-cli/commit/d663d2ace0610923ef30d7496be9083f5080fcbe))
* **deps:** update zarf to v1.1.1 ([#1670](https://github.com/defenseunicorns/uds-cli/issues/1670)) ([436a642](https://github.com/defenseunicorns/uds-cli/commit/436a642cc234adf691dd591bff6db413a8c2ab2c))
* **deps:** update zarf to v1.2.0 ([#1678](https://github.com/defenseunicorns/uds-cli/issues/1678)) ([569ccdd](https://github.com/defenseunicorns/uds-cli/commit/569ccdd5ea551ded63b2915bd4bad5c7b2318753))
* reduce CLI binary size by 10 percent ([#1660](https://github.com/defenseunicorns/uds-cli/issues/1660)) ([5c7530e](https://github.com/defenseunicorns/uds-cli/commit/5c7530e5d1b537cf7bbcc197c6dc2e75e5de65b1))

## [0.43.0](https://github.com/defenseunicorns/uds-cli/compare/v0.42.0...v0.43.0) (2026-12-07)


### ⚠ BREAKING CHANGES

* **next:** Go clients constructing spec.UnsupportedBundleAPIVersionError with an unkeyed composite literal must name the Actual and Expected fields. Clients extracting HCL parse diagnostics with errors.As should use *bundle.HCLDiagnosticError and read Line and Column.

### Features

* **next:** support sensitive HCL expressions and typed diagnostics ([7837e87](https://github.com/defenseunicorns/uds-cli/commit/7837e8793dcfd412f7b626d37d4ddb1218e28bc0))
* **next:** zarf init customization ([#1642](https://github.com/defenseunicorns/uds-cli/issues/1642)) ([ec9bf33](https://github.com/defenseunicorns/uds-cli/commit/ec9bf332ccfdfe9e328d32816b5924b8192cc5ab))
* show package download progress during bundle creation ([#1648](https://github.com/defenseunicorns/uds-cli/issues/1648)) ([12571bf](https://github.com/defenseunicorns/uds-cli/commit/12571bfb4f96d16c540827419fe3b73b59541d8f))


### Miscellaneous

* **deps:** update application-deps ([#1628](https://github.com/defenseunicorns/uds-cli/issues/1628)) ([f2d0c60](https://github.com/defenseunicorns/uds-cli/commit/f2d0c6049c478aed4f0d1739e437f5b0f31842f5))
* **deps:** update support-deps ([#1630](https://github.com/defenseunicorns/uds-cli/issues/1630)) ([f1e1cd9](https://github.com/defenseunicorns/uds-cli/commit/f1e1cd9f70be9c0bac3a5a302841547e089c5182))
* **deps:** update zarf to v1.1.0 ([#1653](https://github.com/defenseunicorns/uds-cli/issues/1653)) ([fe92c02](https://github.com/defenseunicorns/uds-cli/commit/fe92c02eb70f1713b41650d16b7268f65c019559))

## [0.42.0](https://github.com/defenseunicorns/uds-cli/compare/v0.41.0...v0.42.0) (2026-11-18)


### ⚠ BREAKING CHANGES

* **deps:** update zarf to v1

### Features

* **next:** add bundle deployment timeout and Zarf retry options ([#1625](https://github.com/defenseunicorns/uds-cli/issues/1625)) ([cb093d7](https://github.com/defenseunicorns/uds-cli/commit/cb093d7b94cf362e699c4197f721c0adad61efe7))
* **next:** add oci layer caching ([#1617](https://github.com/defenseunicorns/uds-cli/issues/1617)) ([39e635a](https://github.com/defenseunicorns/uds-cli/commit/39e635a6a16234b69a8b1819ba8d42879a1a5799))


### Bug Fixes

* broken publishing in split-host deployments ([#1639](https://github.com/defenseunicorns/uds-cli/issues/1639)) ([645429e](https://github.com/defenseunicorns/uds-cli/commit/645429e974d0df2596b645b809f62a63c1889793))
* bump Brotli dependency to v1.2.7 ([#1633](https://github.com/defenseunicorns/uds-cli/issues/1633)) ([4f91e7a](https://github.com/defenseunicorns/uds-cli/commit/4f91e7aa68a710e601171e4e0f5ca2e7e2927608))
* reject Next bundles in Legacy commands ([#1631](https://github.com/defenseunicorns/uds-cli/issues/1631)) ([da97fbb](https://github.com/defenseunicorns/uds-cli/commit/da97fbbf493452526333431dd9f50523a11d7378))


### Miscellaneous

* **deps:** update application deps ([#1643](https://github.com/defenseunicorns/uds-cli/issues/1643)) ([2f86656](https://github.com/defenseunicorns/uds-cli/commit/2f86656f1e81ef9adda14a3031d3b4fce87e888a))
* **deps:** update zarf to v1 ([e9f7054](https://github.com/defenseunicorns/uds-cli/commit/e9f70540b9a69c763f7cdda8b7a151f595f0aaa1))

## [0.41.0](https://github.com/defenseunicorns/uds-cli/compare/v0.40.0...v0.41.0) (2026-11-03)


### ⚠ BREAKING CHANGES

* Legacy Go integrations must use Zarf's api.Package and api.Component types for package readers and fetchers. CLI commands and Next public APIs remain compatible.

### Features

* add Zarf package disassembly/reassembly flows ([#1520](https://github.com/defenseunicorns/uds-cli/issues/1520)) ([60c5cfb](https://github.com/defenseunicorns/uds-cli/commit/60c5cfbc6a2a57d21226c04636221ed79a221302))
* **bundle:** prepare deploy source from read-only oras target ([#1623](https://github.com/defenseunicorns/uds-cli/issues/1623)) ([18cae3b](https://github.com/defenseunicorns/uds-cli/commit/18cae3bb8e978331904b704ea38821b84bada8d9))
* support Zarf beta schemas in both CLI modes ([74b2549](https://github.com/defenseunicorns/uds-cli/commit/74b2549c784a93a2f4184bba431022b75a321e7d))


### Bug Fixes

* testsuite fixed for the release ([#1629](https://github.com/defenseunicorns/uds-cli/issues/1629)) ([7f7b7d0](https://github.com/defenseunicorns/uds-cli/commit/7f7b7d0c2735dd81ad0e4816ee0a98099e102318))


### Miscellaneous

* **deps:** update application-deps ([#1612](https://github.com/defenseunicorns/uds-cli/issues/1612)) ([f3c72f2](https://github.com/defenseunicorns/uds-cli/commit/f3c72f2b6ce5e3f7fe16df6be69da1096a180da3))
* **deps:** update support-deps ([#1620](https://github.com/defenseunicorns/uds-cli/issues/1620)) ([1d77910](https://github.com/defenseunicorns/uds-cli/commit/1d779101871b7bf1b73b4c6d2039b515d8da0fdd))
* **deps:** update zarf to v0.89.0 ([#1624](https://github.com/defenseunicorns/uds-cli/issues/1624)) ([a6d26b3](https://github.com/defenseunicorns/uds-cli/commit/a6d26b3a126341afe43500b31ec6a4510e8425e7))

## [0.40.0](https://github.com/defenseunicorns/uds-cli/compare/v0.39.0...v0.40.0) (2026-10-21)


### ⚠ BREAKING CHANGES

* **deps:** Zarf package creation now packages symlink target contents, including files outside the source tree, and fails on dangling links. Review symlinks before rebuilding packages. Additionally, UDS CLI library users who access Zarf package definitions through deployment hooks or custom loaders may need to update their code for Zarf v0.88’s public API changes.

### Features

* add a skill for migrating legacy bundle manifests to Bundles Next HCL ([#1544](https://github.com/defenseunicorns/uds-cli/issues/1544)) ([01f8d23](https://github.com/defenseunicorns/uds-cli/commit/01f8d23f76d3995dcc3ef374d98579d413aebe9e))
* allow configuring injector image on init ([#1614](https://github.com/defenseunicorns/uds-cli/issues/1614)) ([6c30541](https://github.com/defenseunicorns/uds-cli/commit/6c305413b696a8cd113fc88a69b105628e82a35b))
* skip architecture check ([#1615](https://github.com/defenseunicorns/uds-cli/issues/1615)) ([53483c0](https://github.com/defenseunicorns/uds-cli/commit/53483c01e3452e027674ecea674855957a17cae2))


### Miscellaneous

* bump go versions in go.mod and mise.toml ([#1618](https://github.com/defenseunicorns/uds-cli/issues/1618)) ([00137a9](https://github.com/defenseunicorns/uds-cli/commit/00137a9d133b5146481dc8dc010a21812b891a61))
* **deps:** update application dependencies to v0.24.0 ([#1596](https://github.com/defenseunicorns/uds-cli/issues/1596)) ([7a70538](https://github.com/defenseunicorns/uds-cli/commit/7a705381999d4a1dc75aaa9691b8fcd3c7d001dd))
* **deps:** update application-deps ([#1600](https://github.com/defenseunicorns/uds-cli/issues/1600)) ([786c023](https://github.com/defenseunicorns/uds-cli/commit/786c023a54328feab86ed7b6d7588e3bacb1aea6))
* **deps:** update support-deps ([#1588](https://github.com/defenseunicorns/uds-cli/issues/1588)) ([5b724fb](https://github.com/defenseunicorns/uds-cli/commit/5b724fb3dfb132d5459faa8024fd1a73bf0a626c))
* **deps:** update support-deps ([#1593](https://github.com/defenseunicorns/uds-cli/issues/1593)) ([a53fb24](https://github.com/defenseunicorns/uds-cli/commit/a53fb2444514660f805cbf28635fc2df5964683d))
* **deps:** update support-deps ([#1597](https://github.com/defenseunicorns/uds-cli/issues/1597)) ([340607a](https://github.com/defenseunicorns/uds-cli/commit/340607a470fc199a40cece852542f992ae7dc4a9))
* **deps:** update support-deps ([#1608](https://github.com/defenseunicorns/uds-cli/issues/1608)) ([0edac8b](https://github.com/defenseunicorns/uds-cli/commit/0edac8b5ad053dfdf0430b2df9dd804c90d60787))
* **deps:** update support-deps ([#1610](https://github.com/defenseunicorns/uds-cli/issues/1610)) ([e9f80a2](https://github.com/defenseunicorns/uds-cli/commit/e9f80a2fc617b6f38ff668b52ad96a091fe7c90c))
* **deps:** update support-deps ([#1619](https://github.com/defenseunicorns/uds-cli/issues/1619)) ([84a694c](https://github.com/defenseunicorns/uds-cli/commit/84a694ce4ef871dee5c8f25ed61c64805789f68a))
* **deps:** update support-deps to v1.15.0 ([#1609](https://github.com/defenseunicorns/uds-cli/issues/1609)) ([ca56bbe](https://github.com/defenseunicorns/uds-cli/commit/ca56bbe70d59b8d617dfc6c8c5fb2f2cd1a5af5e))
* **deps:** update zarf to v0.88.0 ([435df5f](https://github.com/defenseunicorns/uds-cli/commit/435df5f85f93f7c3230200a7d20c716900e4e435))
* **deps:** upgrade golang.org/x/net to v0.60.0 ([d05b8af](https://github.com/defenseunicorns/uds-cli/commit/d05b8afdd3ba19999670f0671117e3312ae3c183))

## [0.39.0](https://github.com/defenseunicorns/uds-cli/compare/v0.38.0...v0.39.0) (2026-10-06)


### ⚠ BREAKING CHANGES

* **deps:** Zarf v0.87 breaking changes. See: https://github.com/zarf-dev/zarf/releases/tag/v0.87.0 ([#1585](https://github.com/defenseunicorns/uds-cli/pull/1585)) ([ee139b9](https://github.com/defenseunicorns/uds-cli/commit/ee139b913734931e21b7485440f50abeb4328080))

### Features

* **bundle:** add resume support to deploy ([#1559](https://github.com/defenseunicorns/uds-cli/issues/1559)) ([d13efe4](https://github.com/defenseunicorns/uds-cli/commit/d13efe48941ea3471bd92b6721301aa68b2cfd92))
* **next:** override config vars via cli ([#1564](https://github.com/defenseunicorns/uds-cli/issues/1564)) ([968a153](https://github.com/defenseunicorns/uds-cli/commit/968a153745c0da1ec887eb67a5308e222f1a6b36))


### Bug Fixes

* **next:** improve local artifact inspection performance ([#1579](https://github.com/defenseunicorns/uds-cli/issues/1579)) ([8af3b5e](https://github.com/defenseunicorns/uds-cli/commit/8af3b5e02d0e9b5018cd87420d7145f421c08216))
* revert release 0.39.0 ([#1589](https://github.com/defenseunicorns/uds-cli/issues/1589)) ([79c2c58](https://github.com/defenseunicorns/uds-cli/commit/79c2c58b1ff8e601de671c31ec5a04b270fa4c06))


### Miscellaneous

* **ci:** validate Renovate configuration ([#1587](https://github.com/defenseunicorns/uds-cli/issues/1587)) ([ded5010](https://github.com/defenseunicorns/uds-cli/commit/ded501028b879616f862c29065a00d174448277d))
* **deps:** update application-deps ([#1568](https://github.com/defenseunicorns/uds-cli/issues/1568)) ([7b85112](https://github.com/defenseunicorns/uds-cli/commit/7b85112cf746f4a1dc4f981608bbe92601513d03))
* **deps:** update application-deps to v0.37.1 ([#1582](https://github.com/defenseunicorns/uds-cli/issues/1582)) ([05a627e](https://github.com/defenseunicorns/uds-cli/commit/05a627e9059764457176713da682a6a7ef15c1b3))
* **deps:** update support dependencies to v2026.9.12 ([#1572](https://github.com/defenseunicorns/uds-cli/issues/1572)) ([11e098a](https://github.com/defenseunicorns/uds-cli/commit/11e098a49ca3388c39f13a065ded1069b2db358e))
* **deps:** update support dependencies to v4.38.1 ([#1571](https://github.com/defenseunicorns/uds-cli/issues/1571)) ([cbc46e1](https://github.com/defenseunicorns/uds-cli/commit/cbc46e17bf09d33c603d5f7d4b44e3e81e0febe9))
* **deps:** update support-deps ([#1567](https://github.com/defenseunicorns/uds-cli/issues/1567)) ([a0ed934](https://github.com/defenseunicorns/uds-cli/commit/a0ed934c99d1a92588bf93e74d5c14ebcbfd7f4e))
* **deps:** update support-deps ([#1578](https://github.com/defenseunicorns/uds-cli/issues/1578)) ([d2f27f0](https://github.com/defenseunicorns/uds-cli/commit/d2f27f00ae4bfe4e371a5219246a732e21035140))
* **deps:** update support-deps ([#1581](https://github.com/defenseunicorns/uds-cli/issues/1581)) ([a982a99](https://github.com/defenseunicorns/uds-cli/commit/a982a9936c21df22a4e4ccb50cc48d1256d1a771))
* **deps:** update support-deps ([#1583](https://github.com/defenseunicorns/uds-cli/issues/1583)) ([469e28e](https://github.com/defenseunicorns/uds-cli/commit/469e28e5852f47d33abbba6a99b9b1ffabc86c34))
* **deps:** update support-deps ([#1584](https://github.com/defenseunicorns/uds-cli/issues/1584)) ([1a98aa9](https://github.com/defenseunicorns/uds-cli/commit/1a98aa9a8562847866ba95a80bd0d584be24d319))
* **deps:** update zarf to v0.87.0 ([#1585](https://github.com/defenseunicorns/uds-cli/issues/1585)) ([ee139b9](https://github.com/defenseunicorns/uds-cli/commit/ee139b913734931e21b7485440f50abeb4328080))
* **main:** release 0.39.0 ([#1570](https://github.com/defenseunicorns/uds-cli/issues/1570)) ([7df22a8](https://github.com/defenseunicorns/uds-cli/commit/7df22a8e28dc67b32129d1858b1ff5cfed8c7fcf))
* **next:** standardize using zarf helpers for parsing ([#1577](https://github.com/defenseunicorns/uds-cli/issues/1577)) ([2de35de](https://github.com/defenseunicorns/uds-cli/commit/2de35de946de2ab42d85aaf5d589d4f0ae13081d))
* update uds-k3d to 0.21.2 ([#1591](https://github.com/defenseunicorns/uds-cli/issues/1591)) ([053d9c9](https://github.com/defenseunicorns/uds-cli/commit/053d9c9501031d4bb30c9771c7bfdd0ddc37e146))

## [0.38.0](https://github.com/defenseunicorns/uds-cli/compare/v0.37.0...v0.38.0) (2026-09-18)


### ⚠ BREAKING CHANGES

* **next:** split remove into 2 commands ([#1545](https://github.com/defenseunicorns/uds-cli/issues/1545))

### Features

* **next:** split remove into 2 commands ([#1545](https://github.com/defenseunicorns/uds-cli/issues/1545)) ([6160987](https://github.com/defenseunicorns/uds-cli/commit/6160987e1c0005bc6816b739fe02520dbdb316e1))


### Bug Fixes

* improve error for missing unsigned pkg deploy flag ([#1560](https://github.com/defenseunicorns/uds-cli/issues/1560)) ([cf4cde1](https://github.com/defenseunicorns/uds-cli/commit/cf4cde12805fe4e6bb7daec7a61615e275a57474))
* **legacy:** don't print full bundle config in debug log message ([#1557](https://github.com/defenseunicorns/uds-cli/issues/1557)) ([f594cde](https://github.com/defenseunicorns/uds-cli/commit/f594cde78395eb5793795ba871dd317dd85d09c4))
* narrow error check and message to only unsigned bundles ([#1563](https://github.com/defenseunicorns/uds-cli/issues/1563)) ([a507542](https://github.com/defenseunicorns/uds-cli/commit/a5075425b7f0c4cace658b9a451d67bfdac06486))
* require --architecture to be non-empty ([#1552](https://github.com/defenseunicorns/uds-cli/issues/1552)) ([4609795](https://github.com/defenseunicorns/uds-cli/commit/4609795f2c47959624c31d507d9ca4d4baa4ba27))


### Miscellaneous

* **ci:** add check to verify vendored dependencies ([#1551](https://github.com/defenseunicorns/uds-cli/issues/1551)) ([37bdfa2](https://github.com/defenseunicorns/uds-cli/commit/37bdfa23c8e27302bbe272e12b546d7f095b357d))
* **deps:** update application-deps ([#1542](https://github.com/defenseunicorns/uds-cli/issues/1542)) ([91302e7](https://github.com/defenseunicorns/uds-cli/commit/91302e7387adbe67fe2c0f6b7128561b7708fcb2))
* **deps:** update support dependencies to v1.28.2 ([#1548](https://github.com/defenseunicorns/uds-cli/issues/1548)) ([909542c](https://github.com/defenseunicorns/uds-cli/commit/909542cce09d549b44ef928771b4e74fb7eda46e))
* **deps:** update support dependencies to v2026.9.10 ([#1561](https://github.com/defenseunicorns/uds-cli/issues/1561)) ([932bf1a](https://github.com/defenseunicorns/uds-cli/commit/932bf1a207c4c490f5cabcc1a05ce6bbb46b3a0f))
* **deps:** update support dependencies to v2026.9.5 ([#1550](https://github.com/defenseunicorns/uds-cli/issues/1550)) ([e18db51](https://github.com/defenseunicorns/uds-cli/commit/e18db515521792961b4ec76baf44ec3cb56b6313))
* **deps:** update support dependencies to v2026.9.9 ([#1556](https://github.com/defenseunicorns/uds-cli/issues/1556)) ([c64fdbc](https://github.com/defenseunicorns/uds-cli/commit/c64fdbc434e4a472520ea8f3212adf916e84009d))
* **deps:** update support dependencies to v4.4.0 ([#1566](https://github.com/defenseunicorns/uds-cli/issues/1566)) ([f941dd7](https://github.com/defenseunicorns/uds-cli/commit/f941dd7a8bc677f2e742ecf41452127c174a973f))
* **deps:** update support-deps ([#1543](https://github.com/defenseunicorns/uds-cli/issues/1543)) ([a021015](https://github.com/defenseunicorns/uds-cli/commit/a021015dc998e50ba2bedb9325b133e4335e0c81))
* **deps:** update support-deps ([#1547](https://github.com/defenseunicorns/uds-cli/issues/1547)) ([7c5ee3c](https://github.com/defenseunicorns/uds-cli/commit/7c5ee3cf0f71f29b2e9ff82762e46547304dc044))
* **deps:** update support-deps ([#1549](https://github.com/defenseunicorns/uds-cli/issues/1549)) ([41da334](https://github.com/defenseunicorns/uds-cli/commit/41da334ae3dff6524270fabadc61108056ef6235))
* **deps:** update support-deps ([#1554](https://github.com/defenseunicorns/uds-cli/issues/1554)) ([4679fc1](https://github.com/defenseunicorns/uds-cli/commit/4679fc175e4b7044a1d51ffab49503f30bc00c7a))
* **deps:** update support-deps ([#1558](https://github.com/defenseunicorns/uds-cli/issues/1558)) ([f5fdfd9](https://github.com/defenseunicorns/uds-cli/commit/f5fdfd975dd037373d3ab2f62b2dc155738841d8))
* **deps:** update support-deps ([#1565](https://github.com/defenseunicorns/uds-cli/issues/1565)) ([d98b9df](https://github.com/defenseunicorns/uds-cli/commit/d98b9df974621848f3f7fc92912c57eb2755b09e))
* **deps:** update support-deps to v1.13.0 ([#1562](https://github.com/defenseunicorns/uds-cli/issues/1562)) ([3ac25f6](https://github.com/defenseunicorns/uds-cli/commit/3ac25f69ccdf32fd1fbd965474c581ff5b31806f))
* **next:** adr about the implementation of uds tools ([#1541](https://github.com/defenseunicorns/uds-cli/issues/1541)) ([e6498cb](https://github.com/defenseunicorns/uds-cli/commit/e6498cbd22d71790983de84c0e53b12eebbf340e))

## [0.37.0](https://github.com/defenseunicorns/uds-cli/compare/v0.36.0...v0.37.0) (2026-09-08)


### ⚠ BREAKING CHANGES

* **next:** operator monitor command ([#1528](https://github.com/defenseunicorns/uds-cli/issues/1528))
* keep CLI features out of Zarf tools ([#1525](https://github.com/defenseunicorns/uds-cli/issues/1525))
* **next:** artifact support for remove ([#1477](https://github.com/defenseunicorns/uds-cli/issues/1477))

### Features

* add release-please ([#1536](https://github.com/defenseunicorns/uds-cli/issues/1536)) ([14e8260](https://github.com/defenseunicorns/uds-cli/commit/14e82604cd0289d86a63704d1e326d142ecdf868))
* **next:** artifact support for remove ([#1477](https://github.com/defenseunicorns/uds-cli/issues/1477)) ([6293c41](https://github.com/defenseunicorns/uds-cli/commit/6293c41c07f3731b9e59fa76bbb98e30e5776c38))
* **next:** operator monitor command ([#1528](https://github.com/defenseunicorns/uds-cli/issues/1528)) ([9b8a6b0](https://github.com/defenseunicorns/uds-cli/commit/9b8a6b06ce66bb2b3cff78b1d0e4d94cb161bb4e))
* **release:** align snapshot releases with CLI Next ([#1521](https://github.com/defenseunicorns/uds-cli/issues/1521)) ([762b914](https://github.com/defenseunicorns/uds-cli/commit/762b9142cbf44c8a77a6cddbba7bb813752a8bba))


### Bug Fixes

* **deps:** update application-deps ([#1529](https://github.com/defenseunicorns/uds-cli/issues/1529)) ([ebe08bc](https://github.com/defenseunicorns/uds-cli/commit/ebe08bc3d08356ea16100b0dbddd98903e0ef15d))
* fixing dev-docs paths ([#1526](https://github.com/defenseunicorns/uds-cli/issues/1526)) ([f3c2903](https://github.com/defenseunicorns/uds-cli/commit/f3c29038e3cdb9c1a3344ff71dfd5ad88ced432f))
* gitleaks shall ignore uds-docs ([#1527](https://github.com/defenseunicorns/uds-cli/issues/1527)) ([fb6677c](https://github.com/defenseunicorns/uds-cli/commit/fb6677c5b48b5de911bcb551c2402af3d37a6fc2))
* keep CLI features out of Zarf tools ([#1525](https://github.com/defenseunicorns/uds-cli/issues/1525)) ([54f47d3](https://github.com/defenseunicorns/uds-cli/commit/54f47d3e7b3b8c446497b98b456c69b7a2400203))
* **legacy:** preserve --set overrides after config reload ([#1533](https://github.com/defenseunicorns/uds-cli/issues/1533)) ([7e12795](https://github.com/defenseunicorns/uds-cli/commit/7e12795a84384a51b619be3b07992550ad8803cc))


### Miscellaneous

* configure Renovate for vendored dependencies ([#1499](https://github.com/defenseunicorns/uds-cli/issues/1499)) ([caa08ea](https://github.com/defenseunicorns/uds-cli/commit/caa08eaaad5611e7949aedb7df1fdd06cbfa14d4))
* **deps:** update support dependencies to v2026.9.1 ([#1534](https://github.com/defenseunicorns/uds-cli/issues/1534)) ([d788c8a](https://github.com/defenseunicorns/uds-cli/commit/d788c8a8fb1c3faab006aee168079569d03d31b4))
* **deps:** update support-deps ([#1452](https://github.com/defenseunicorns/uds-cli/issues/1452)) ([bdb5643](https://github.com/defenseunicorns/uds-cli/commit/bdb56435ab9c0611890b80e7a0296346390a9c70))
* **deps:** update support-deps ([#1532](https://github.com/defenseunicorns/uds-cli/issues/1532)) ([06cdc3b](https://github.com/defenseunicorns/uds-cli/commit/06cdc3bcb275f76baaf771d8aa21c84b3eccaea7))
* **deps:** update support-deps ([#1537](https://github.com/defenseunicorns/uds-cli/issues/1537)) ([c283fdd](https://github.com/defenseunicorns/uds-cli/commit/c283fdd8a98d5a6fa2403737cdafd9e81b9ef91d))
* **deps:** update zarf to v0.84.0 ([#1475](https://github.com/defenseunicorns/uds-cli/issues/1475)) ([c6c38ed](https://github.com/defenseunicorns/uds-cli/commit/c6c38edc3edb5e4371356106c6af3f3c446cfd9b))
* **deps:** update zarf to v0.85.0 ([#1538](https://github.com/defenseunicorns/uds-cli/issues/1538)) ([3c6b085](https://github.com/defenseunicorns/uds-cli/commit/3c6b085cbd30df5f330a55a47f28780f20646c04))
* **docs:** add ai guidance ([#1471](https://github.com/defenseunicorns/uds-cli/issues/1471)) ([4eb05e5](https://github.com/defenseunicorns/uds-cli/commit/4eb05e5299c592daa263017eebd9e7f5b09920ec))
* **docs:** add cli next docs how to guides ([#1523](https://github.com/defenseunicorns/uds-cli/issues/1523)) ([6365ecc](https://github.com/defenseunicorns/uds-cli/commit/6365ecc3122a754b2836891444dbd77fc1d98323))
* **docs:** choosing a deployment tool doc ([#1522](https://github.com/defenseunicorns/uds-cli/issues/1522)) ([04d27f7](https://github.com/defenseunicorns/uds-cli/commit/04d27f734a7305834fc4ec1c39c4174befd78ee7))
