# 维护规矩 / Rules for this repository

通用的参与、提交和隐私规矩见 [ModAVD 的 AGENTS.md](https://github.com/ModAVD/ModAVD/blob/main/AGENTS.md)。这里只写本仓库自己的。
The general rules are in [ModAVD's AGENTS.md](https://github.com/ModAVD/ModAVD/blob/main/AGENTS.en.md). Here are only this repository's own.

- **只放源码。** 不发 Release，不传附件，不提交编译出的文件，CI 不上传产物，也不链接到别处现成的文件。
  **Source only.** No releases, no attachments, no built files in the repository, no artifacts from CI, and no links to built files elsewhere.
- 权限、配对和有效期都由管理器决定，模块不自己放行，也不开放本机端口。改动和管理器的约定时，先改管理器的 `internal/remotemodule`，再改 `internal/manager`，不兼容的改动要加接口版本。
  Permissions, pairing and expiry are the manager's. The module lets nobody in by itself and opens no ports. A change of what is agreed with the manager starts in the manager's `internal/remotemodule`; an incompatible one gets a new interface version.
- 登录网址、密钥和来访者的地址不写进日志或标准错误。
  The page to sign in, keys and addresses of visitors go neither into a log nor to standard error.
- 升级 `tailscale.com` 后，`internal/node` 的用例必须通过：它们检查没有开放端口。同时更新 `NOTICE`。
  After an upgrade of `tailscale.com` the tests of `internal/node` have to pass: they check that no port is open. Update `NOTICE` as well.
- 说明有中英两份，一起改。
  There is a Chinese and an English README: change both.
