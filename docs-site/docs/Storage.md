# 保存方法配置

检测结果始终保存在本地 `output/` 目录：按组切分的产物在 `output/groups/<组名>/`，
加密分享文件在 `output/sub/`。

`save-method` 目前没有接入调度：R2、Gist、WebDAV、S3 的上传实现仍在 `save/method/`，
但检测流程不会调用它们，配置了也不会上传。以下链接仅作部署参考：

- R2：保存到 Cloudflare R2（参见 [R2 保存方法](method-r2)）。
- Gist：保存到 GitHub Gist（参见 [Gist 保存方法](method-gist)）。
- WebDAV：保存到 WebDAV 服务器（参见 [WebDAV 保存方法](method-webdav)）。
- S3：保存到 S3 对象存储。
