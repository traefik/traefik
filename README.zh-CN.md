[English](./README.md) | 简体中文

<p align="center">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="docs/content/assets/img/traefik.logo-dark.png">
      <source media="(prefers-color-scheme: light)" srcset="docs/content/assets/img/traefik.logo.png">
      <img alt="Traefik" title="Traefik" src="docs/content/assets/img/traefik.logo.png">
    </picture>
</p>

[![Docs](https://img.shields.io/badge/docs-current-brightgreen.svg)](https://doc.traefik.io/traefik)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](https://github.com/traefik/traefik/blob/master/LICENSE.md)
[![Join the community support forum at https://community.traefik.io/](https://img.shields.io/badge/style-register-green.svg?style=social&label=Discourse)](https://community.traefik.io/)
[![Twitter](https://img.shields.io/twitter/follow/traefik.svg?style=social)](https://twitter.com/intent/follow?screen_name=traefik)

Traefik（读作 _traffic_）是一个现代 HTTP 反向代理与负载均衡器，让微服务部署变得简单。
Traefik 可与你现有的基础设施组件集成（[Docker](https://www.docker.com/)、[Swarm mode](https://docs.docker.com/engine/swarm/)、[Kubernetes](https://kubernetes.io)、[Consul](https://www.consul.io/)、[Etcd](https://coreos.com/etcd/)、[Rancher v2](https://rancher.com)、[Amazon ECS](https://aws.amazon.com/ecs) 等），并自动、动态地完成自身配置。
将 Traefik 指向你的编排器，应该就是_唯一_需要的配置步骤。

---

. **[概览](#overview)** .
**[功能特性](#features)** .
**[支持的后端](#supported-backends)** .
**[快速开始](#quickstart)** .
**[Web UI](#web-ui)** .
**[文档](#documentation)** .

. **[支持](#support)** .
**[发布周期](#release-cycle)** .
**[参与贡献](#contributing)** .
**[维护者](#maintainers)** .
**[致谢](#credits)** .

---

:warning: 迁移到 Traefik 新的主版本时，请参阅[迁移指南](https://doc.traefik.io/traefik/migrate/v2-to-v3/)，以确保平稳过渡并了解所有破坏性变更。


<a id="overview"></a>
## 概览

假设你借助编排器（如 Swarm 或 Kubernetes）或服务注册中心（如 etcd 或 Consul）部署了一批微服务。
现在你希望用户能够访问这些微服务，因此需要一个反向代理。

传统反向代理要求你为_每个_微服务_逐一_配置将路径和子域名连接起来的路由。
在每天多次添加、移除、终止、升级或扩缩服务的环境中，保持路由更新会变得乏味不堪。

**这时 Traefik 就能帮上忙！**

Traefik 监听你的服务注册中心/编排器 API，并即时生成路由，让你的微服务连接到外部世界——无需你再做任何干预。

**运行 Traefik，让它替你完成这些工作！**
_（当然，如果你更愿意手动配置某些路由，Traefik 也支持！）_

![Architecture](docs/content/assets/img/traefik-architecture.png)

<a id="features"></a>
## 功能特性

- 持续更新配置（无需重启！）
- 支持多种负载均衡算法
- 借助 [Let's Encrypt](https://letsencrypt.org) 为微服务提供 HTTPS（支持通配符证书）
- 熔断器、重试
- 通过简洁的 Web UI 直观查看运行状态
- 支持 WebSocket、HTTP/2、gRPC
- 提供指标（Rest、Prometheus、Datadog、Statsd、InfluxDB 2.X）
- 保留访问日志（JSON、CLF）
- 快速
- 暴露 Rest API
- 打包为单个二进制文件（用 :heart: 以 Go 编写），并提供[官方](https://hub.docker.com/_/traefik) Docker 镜像

<a id="supported-backends"></a>
## 支持的后端

- [Docker](https://doc.traefik.io/traefik/reference/install-configuration/providers/docker/) / [Swarm mode](https://doc.traefik.io/traefik/reference/install-configuration/providers/swarm/)
- [Kubernetes](https://doc.traefik.io/traefik/reference/install-configuration/providers/kubernetes/kubernetes-crd/)
- [ECS](https://doc.traefik.io/traefik/reference/install-configuration/providers/others/ecs/)
- [File](https://doc.traefik.io/traefik/reference/install-configuration/providers/others/file/)

<a id="quickstart"></a>
## 快速开始

想上手体验 Traefik，可以使用文档中的 [5 分钟快速开始](https://doc.traefik.io/traefik/getting-started/docker/)（需要 Docker）。

<a id="web-ui"></a>
## Web UI

你可以访问 Traefik 简洁的 HTML 前端界面。

![Web UI Providers](docs/content/assets/img/webui-dashboard.png)

<a id="documentation"></a>
## 文档

Traefik v3 的完整文档位于 [https://doc.traefik.io/traefik/](https://doc.traefik.io/traefik/)。

<a id="support"></a>
## 支持

如需社区支持，你可以：

- 加入 Traefik 社区论坛：[![Join the chat at https://community.traefik.io/](https://img.shields.io/badge/style-register-green.svg?style=social&label=Discourse)](https://community.traefik.io/)

如需商业支持，请通过邮件联系 [Traefik.io](https://traefik.io)：<mailto:support@traefik.io>。

<a id="download"></a>
## 下载

- 从 [releases](https://github.com/traefik/traefik/releases) 页面获取最新二进制文件，并使用[示例配置文件](https://raw.githubusercontent.com/traefik/traefik/master/traefik.sample.toml)运行它：

```shell
./traefik --configFile=traefik.toml
```

- 或者使用官方精简 Docker 镜像，配合[示例配置文件](https://raw.githubusercontent.com/traefik/traefik/master/traefik.sample.toml)运行：

```shell
docker run -d -p 8080:8080 -p 80:80 -v $PWD/traefik.toml:/etc/traefik/traefik.toml traefik
```

- 或者获取源码：

```shell
git clone https://github.com/traefik/traefik
```

<a id="introductory-videos"></a>
## 入门视频

你可以在 [videos.traefik.io](https://videos.traefik.io) 找到概览与深入讲解视频。

<a id="maintainers"></a>
## 维护者

我们大力倡导开放与分享的理念，坚决反对封闭的精英主义做法。任何有动力、愿意参与这段旅程的人都应该有机会加入核心团队！
这份[文档](docs/content/contributing/maintainers-guidelines.md)介绍了如何成为[维护者团队](docs/content/contributing/maintainers.md)的一员，以及 Traefik 维护者的各项职责与准则。
你也可以在[这份文档](https://github.com/traefik/contributors-guide/blob/master/issue_triage.md)中了解我们评审 pull request 与管理 issue 的流程。

<a id="contributing"></a>
## 参与贡献

如果你想为项目做贡献，请参阅[贡献文档](CONTRIBUTING.md)。

请注意，本项目附带了[贡献者行为准则](CODE_OF_CONDUCT.md)。
参与本项目即表示你同意遵守其条款。

<a id="release-cycle"></a>
## 发布周期

- 我们通常每年发布 3/4 个新版本（例如 1.1.0、1.2.0、1.3.0）。
- 正式发布前会提供候选版本（例如 1.1.0 之前的 1.1.0-rc1、1.1.0-rc2、1.1.0-rc3、1.1.0-rc4）。
- 缺陷修复版本（例如 1.1.1、1.1.2、1.2.1、1.2.3）按需发布（这些版本不包含新功能，仅提供缺陷修复）。

每个版本会一直受支持，直到下一个版本发布（例如 1.1.x 会支持到 1.2.0 发布为止）。

我们使用[语义化版本控制](https://semver.org/)。

<a id="mailing-lists"></a>
## 邮件列表

- 常规公告与新版本发布：发送邮件至 news+subscribe@traefik.io 订阅，或通过[在线浏览页面](https://groups.google.com/a/traefik.io/forum/#!forum/news)查看。
- 安全公告：发送邮件至 security+subscribe@traefik.io 订阅，或通过[在线浏览页面](https://groups.google.com/a/traefik.io/forum/#!forum/security)查看。

<a id="credits"></a>
## 致谢

感谢 [Peka](https://www.instagram.com/pierroks/) 为 Gopher 徽标做出的出色设计！

Traefik 的 Gopher 徽标采用 Creative Commons 3.0 Attributions 许可证。

Traefik 的 Gopher 徽标灵感来自 [Takuya Ueda](https://twitter.com/tenntenn) 制作的 Gopher 贴纸。
最初的 Go Gopher 由 [Renee French](https://reneefrench.blogspot.com/) 设计。
