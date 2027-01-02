# 通知渠道配置（Apprise）

支持 100+ 通知渠道，通过 [Apprise](https://github.com/sinspired/apprise_vercel) 发送通知。

- 中文文档镜像：[文档](https://sinspired.github.io/apprise_vercel/)

## Vercel 部署

点击下方按钮部署到 `Vercel`：

[![Deploy with Vercel](https://vercel.com/button)](https://vercel.com/new/clone?repository-url=https://github.com/sinspired/apprise_vercel&project-name=apprise-vercel&repository-name=apprise-vercel&demo-title=Apprise%20Vercel%20Notify&demo-description=轻量无服务器消息推送，支持%20Bark、ntfy、Discord%20等%20100%2B%20渠道&envLink=https://github.com/sinspired/apprise_vercel/wiki/Deploy)

部署后获取 API 链接，如 `https://projectName.vercel.app/notify`。

建议为 Vercel 项目设置自定义域名（国内访问 Vercel 可能受限）。

## Docker 部署（不支持 arm/v7）

```bash
# 基础运行
docker run --name apprise -p 8000:8000 --restart always -d caronc/apprise:latest

# 使用代理运行
docker run --name apprise \
  -p 8000:8000 \
  -e HTTP_PROXY=http://192.168.1.1:7890 \
  -e HTTPS_PROXY=http://192.168.1.1:7890 \
  --restart always \
  -d caronc/apprise:latest
```

## 配置示例（config.yaml）

```yaml
# -----------通知设置-----------
# 配置通知渠道，将自动发送检测结果通知，新版本通知
# 访问 https://github.com/sinspired/apprise_vercel 部署通知 API 服务
# 按提示部署，建议为 Vercel 项目设置自定义域名（国内访问 Vercel 可能受限）。
# 填写搭建的apprise API server 地址
# 示例：https://notify.xxxx.us.kg/notify
# 需自行搭建 apprise 服务并填写其地址；recipient-url 内的凭据会经该服务转发，请确保服务可信
apprise-api-server: ""
# 通知渠道
# 支持100+ 个通知渠道，详细格式请参照 https://github.com/caronc/apprise
# 格式参考：
# telegram格式：tgram://{bot_token}/{chat_id}
# 钉钉格式：dingtalk://{Secret}@{ApiKey}
# QQ邮箱：mailto://{QQ号}:{邮箱授权码}@qq.com
# 邮箱授权码：设置-账号-POP3/IMAP/SMTP/Exchange/CardDAV/CalDAV服务-开通-继续获取授权码
# 访问 https://sinspired.github.io/apprise_vercel 查看设置 3分钟搞定通知渠道 教程
# 测试通知渠道请使用自建服务的测试页，不要向第三方服务提交真实凭据
recipient-url:
  # - "bark://api.day.app/xxxxxxxxxxxxxxx"
  # - "ntfy://mytopic"
  # - "tgram://xxxxxx/-1002149239223"
  # - "dingtalk://xxxxxx@xxxxxxx"
  # - "mailto://xxxxx:xxxxxx@qq.com"
```

除检测结果与新版本通知外，在支持更新且所需资产就绪的部署中，GeoDB 等资源更新或程序自更新后还会发送通知。当前正式发布没有可用的程序更新资产，默认 Docker 部署不会自动完成程序自更新。

## 域名相关

通知渠道部署需要域名；可以自行注册，下方是注册入口。

[![域名注册](https://img.shields.io/badge/DigitalPlat-注册免费域名-2563eb?style=flat-square&logo=databricks&logoColor=ffffff)](https://dashboard.digitalplat.org/signup?ref=HZcosTVlmQ)


请勿用于非法用途！
