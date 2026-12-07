<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/banner-light.svg">
    <img alt="Hoshiki 星记 — 单一可执行文件 Go + SQLite 个人博客与发布系统" src="docs/assets/banner-light.svg" width="100%">
  </picture>

  <p>
    <a href="README.md">English</a> ·
    <a href="README.zh-TW.md">繁體中文</a> ·
    <strong>简体中文</strong> ·
    <a href="README.ja.md">日本語</a>
  </p>

  <p>
    <a href="https://github.com/hoshimoe/Hoshiki/actions/workflows/check.yml"><img src="https://img.shields.io/github/actions/workflow/status/hoshimoe/Hoshiki/check.yml?branch=main&label=CI&style=flat-square&color=4c5cb2" alt="CI 状态"></a>
    <img src="https://img.shields.io/badge/Go-Pure--Go%20SQLite-b03f34?style=flat-square" alt="Go 与纯 Go SQLite">
    <img src="https://img.shields.io/badge/部署-单一静态二进制-a87a34?style=flat-square" alt="单一静态二进制">
    <img src="https://img.shields.io/badge/主题-4%20套内置%20%2B%20自定义模板-3b4996?style=flat-square" alt="四套内置主题">
    <a href="LICENSE"><img src="https://img.shields.io/badge/许可-MIT-525766?style=flat-square" alt="MIT 许可"></a>
  </p>

  <p>
    <strong>现代、克制、轻巧的 Go + 纯 Go SQLite 单文件自托管博客与发布引擎。</strong><br>
    零运行时依赖、内置四套日夜主题、浏览器端离线压缩全文搜索、沉浸式翻译与无损 Typecho 迁移。
  </p>
</div>

---

## 实拍界面预览

<table>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-day.png" alt="Hoshiki Celestia 日间主题首页">
      <p align="center"><sub><strong>Celestia 星穹・日间</strong> — 纸色墨色、星轨罗盘、朱红印章与公告横幅</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-night.png" alt="Hoshiki Celestia 夜间主题首页">
      <p align="center"><sub><strong>Celestia 星穹・夜间</strong> — 深蓝观星夜空、柔光星点与昼夜自适应切换</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/article-reader.png" alt="Hoshiki 文章阅读页与目录">
      <p align="center"><sub><strong>文章阅读页</strong> — 可折叠文章目录、Chroma 服务端代码高亮与沉浸式翻译</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/admin-console.png" alt="Hoshiki 后台管理界面">
      <p align="center"><sub><strong>独立管理后台</strong> — 文章草稿、历史修订、评论审核、媒体贴图、模块与角色权限</sub></p>
    </td>
  </tr>
</table>

---

## 核心特性

- **单一静态二进制，生产免 Node.js**：所有 Go HTML 模板、CSS、原生 JS 与字型子集均内嵌进单一 `CGO_ENABLED=0` 可执行文件。开发与部署共用纯 Go SQLite 驱动，启用 WAL、`FULL` 同步、外键约束、进程排他锁与修订版本号并发控制。
- **四套内置主题与自定义模板**：内置 **Celestia 星穹**、**Lumen 流光**、**Paper 纸页** 与 **Midnight 夜读**，支持日间、夜间与跟随系统配色，并可挂载自定义主题目录与页面模板（首页、归档、友链、关于、分类板块、宽版、封面页）。
- **零数据库压力的浏览器端搜索**：发布或撤稿时同步更新公开文章的压缩索引，读者开始搜索时按需下载，由 Web Worker 在本地完成中文短词与子串匹配和高亮。
- **面向长文优化的阅读体验**：支持 Markdown / HTML 写作、Chroma 服务端代码高亮、可折叠浮动文章目录、章节 `#` 锚点复制、沉浸式翻译（内置 OpenCC 简繁转换 + 浏览器 Translator API）与图片灯箱。
- **无密码 OIDC 登录与精细角色权限**：不存储本地登录密码，通过 OIDC（Authorization Code + S256 PKCE + RS256 JWKS）验证身份，后端加密保存令牌并支持密钥轮替；角色组支持权限并集分配。
- **无损 Typecho 1.3.0 迁移**：提供 `tools/export-typecho.py` 与四阶段离线迁移（`inspect` → `plan` → `apply` → `verify`），保留旧文章路由兼容映射、评论层级、附件哈希以及 Typecho G 主题评论贴图。
- **可移植导出与快照备份**：支持 `public` / `private` 便携导出（含逐文件 SHA-256 清单）与 SQLite 一致性快照备份/校验还原，GitHub Release 自动构建 25 个平台静态压缩包并附带 `SHA256SUMS` 与构建溯源证明。

---

## 快速开始

### 构建与验证

推荐使用 [hoshi-build](https://github.com/Hoshivel/hoshi-build) 执行 `hoshi test` 与 `hoshi build`，也可直接使用标准工具链：

```sh
go test ./...
go vet ./...
go build -o hoshiki ./cmd/hoshiki
npm ci && npm test
```

### 配置与运行

将 `config.example.yaml` 与 `secrets.example.yaml` 复制到仓库外（密钥文件权限设为 `0600`），修改站点地址与数据路径后执行：

```sh
hoshiki check-config --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki init         --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki serve        --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
```

完整配置、Typecho 迁移命令、模块扩展与部署说明请参阅 [繁體中文完整文件](README.zh-TW.md)、[English Documentation](README.md) 以及 `docs/` 目录下的专题文档。

## 许可证

采用 [MIT 许可证](LICENSE) 开源发布。
