# 刷机网页采用 gh-pages 双目录同源托管固件

在线刷机静态网页部署在 GitHub Pages，使用 `esptool-js` 通过 Web Serial 为**桥接器**刷入最新正式版固件。由于 GitHub Release 附件下载跳转至 `release-assets.githubusercontent.com` 且不返回 `Access-Control-Allow-Origin` 响应头，静态网页无法在浏览器内直接跨域 `fetch()` Release 里的 `.bin` 文件；因此采用 `gh-pages` 分支双目录同源托管：根目录 `/` 存放 `web/` 静态产物，`firmware/` 存放最新正式版分分区 `.bin` 与 `manifest.json`，实现零 CORS、零外部反代与零运行时 GitHub API 依赖，且发布新固件时只需同步 `firmware/` 而无需重新构建网页。

## Considered Options

- **直接从浏览器 `fetch()` GitHub Release 附件**：不可行。`api.github.com` 仅对 Release 元数据接口提供 CORS（且匿名限流 60 次/小时），实际附件下载经 302 跳转至 `release-assets.githubusercontent.com` 后无 CORS 响应头，会被浏览器拦截。
- **通过 `actions/deploy-pages` 部署网页 + 独立分支经 `raw.githubusercontent.com` 或 jsDelivr 跨域拉取固件**：虽支持 CORS，但仍需维护独立二进制分支，且跨源访问稳定性与缓存可控性弱于 GitHub Pages 同源托管。
- **自建外部 CORS 反向代理（如 Cloudflare Worker）转发 Release 附件**：二进制仅保存在 GitHub Release，但引入 GitHub 之外的服务与域名运维成本；不可依赖第三方公共 CORS 代理，以免给刷入芯片的固件引入供应链风险。

## Consequences

- 仓库 GitHub Pages 需配置为从 `gh-pages` 分支根目录部署；`web/` 部署工作流与 Release 固件同步工作流各自只更新 `/` 或 `firmware/` 并保留对方目录，共用串行 `concurrency` 队列（不互相取消）防止并发覆盖，并以单提交覆盖方式避免 `gh-pages` 历史持续膨胀。
- `firmware/manifest.json` 记录版本号、发布时间、分分区 `.bin` 偏移与 SHA-256 校验值、对应 Release 链接及便携版 Windows **上位机**直链地址；网页运行时仅发起同源请求，无需调用 `api.github.com`。
- 仅正式版 `vX.Y.Z` Tag 同步更新 `gh-pages/firmware/`，预发布 Tag（含 `-` 后缀）仅创建 GitHub Pre-release 而不影响线上默认刷机固件；历史版本可通过 GitHub Release 中的固件 `.zip` 配合网页本地导入能力刷入。
