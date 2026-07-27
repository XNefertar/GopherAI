# GopherAI 架构设计说明

## 1. 文档目标

本文档用于沉淀 `GopherAI` 项目的整体架构设计，统一描述以下内容：

- 项目现状架构与能力演进
- 技术栈选型与核心依赖
- 系统模块划分与职责边界
- 核心业务流程与数据流转路径
- 开发、测试、生产环境部署形态
- 当前架构问题与未来目标架构
- 分阶段改造路线图

---

## 2. 项目概览

`GopherAI` 是一个以 Go 为后端、Vue 3 为前端的 AI 应用平台，围绕"多会话 AI 对话"构建，已扩展出图像识别、RAG、TTS、MCP 等多模态能力，并实现了三层渐进式语义路由。

从系统形态上看，当前并不是严格意义上的微服务，而是：

- 单仓库
- 单体后端服务
- 单体前端应用
- 多外部基础设施依赖

即典型的"分层单体 + 基础设施集成"架构。

---

## 3. 能力演进

项目从基础 AI 聊天系统起步，逐步演进为多模态 AI 应用平台，演进路径概括为：

1. 从基础 AI 聊天系统起步
2. 增强会话管理与上下文记忆
3. 引入消息队列进行异步削峰
4. 扩展多模态能力（图像识别、RAG、TTS、MCP）
5. 引入三层渐进式语义路由自动选择模型
6. 实施会话缓存容量治理（惰性加载 + LRU + 空闲回收）

当前已具备的完整能力：

| 能力 | 状态 |
|---|---|
| 用户注册/登录 + JWT 鉴权 | 已落地 |
| 多会话 AI 对话 + SSE 流式输出 | 已落地 |
| RabbitMQ 异步消息落库 | 已落地 |
| 图像识别（ONNXRuntime + MobileNetV2） | 已落地 |
| RAG 检索增强生成 | 已落地 |
| 文件上传 | 已落地 |
| TTS 语音合成 | 已落地 |
| MCP 工具调用 | 已落地 |
| 三层渐进式语义路由 | 已落地 |
| 会话惰性加载 + LRU 容量治理 | 已落地 |
| 应用优雅退出 | 已落地 |

---

## 4. 整体技术栈

## 4.1 后端

- 语言：Go 1.24
- Web 框架：Gin
- ORM：GORM
- 配置：TOML
- 鉴权：JWT
- 邮件：SMTP + `gomail`
- UUID：`google/uuid`

## 4.2 AI 能力层

- 大模型接入框架：EINO
- OpenAI/兼容接口模型：通过 `eino-ext/components/model/openai`
- Ollama：保留扩展接口
- RAG 向量化：阿里百炼兼容 Embedding
- MCP：`mark3labs/mcp-go`

## 4.3 数据与中间件

- 关系型数据库：MySQL
- 缓存：Redis
- 向量检索：Redis + RediSearch Vector Index
- 消息队列：RabbitMQ

## 4.4 多模态能力

- 图像识别：ONNXRuntime + MobileNetV2
- 文本转语音：百度 TTS API

## 4.5 前端

- 框架：Vue 3
- 路由：Vue Router 4
- 请求库：Axios
- UI 组件：Element Plus
- 构建工具：Vue CLI / Webpack

---

## 5. 现状架构图

```mermaid
flowchart LR
    U[用户浏览器] --> FE[Vue3 前端]
    FE -->|/api 代理| GIN[Gin 后端]

    GIN --> ROUTER[Router / Controller / Service]
    GIN --> SEMROUTE[语义路由器 /debug/router/stats]
    ROUTER --> MANAGER[AIHelperManager]
    MANAGER --> FACTORY[AIModelFactory]

    FACTORY --> LLM1[聊天模型]
    FACTORY --> LLM2[RAG 模型]
    FACTORY --> LLM3[MCP 模型]
    FACTORY --> LLM4[Ollama 模型]

    ROUTER --> MYSQL[(MySQL)]
    ROUTER --> REDIS[(Redis)]
    ROUTER --> MQ[(RabbitMQ)]
    MQ --> CONSUMER[消息消费者]
    CONSUMER --> MYSQL

    ROUTER --> FS[本地文件 uploads]
    FS --> VECTOR[Redis 向量索引]

    ROUTER --> ONNX[ONNXRuntime 图像推理]
    ROUTER --> TTS[百度 TTS 服务]

    LLM3 --> MCP[MCP Server]
    MCP --> TOOL[外部工具 API]

    SEMROUTE -.->|自动选择| FACTORY
```

### 5.1 现状架构特征

- 后端是单体应用，内部采用分层结构
- 模型管理采用工厂模式，业务层只感知 `modelType`
- 三层渐进式语义路由器自动选择最优模型（Step 0 关键词短路 → L1 Embedding 匹配 → L2 LLM 分类 → L3 规则兜底）
- 会话上下文以内存 + LRU 容量治理为核心，数据库用于持久化与重建
- 高并发聊天写入通过 RabbitMQ 异步削峰
- RAG 依赖 Redis 向量索引和本地文件系统
- MCP 作为附加工具链集成存在，尚未成为统一能力网关

---

## 6. 系统模块划分与职责

## 6.1 目录结构概览

```text
GopherAI/
├── app/             # 应用骨架（Bootstrap）：依赖装配、启动/停止生命周期
├── common/          # 基础设施与通用能力
├── config/          # 配置定义与 TOML 配置文件
├── controller/      # HTTP 控制层
├── dao/             # 数据访问层
├── middleware/      # 中间件
├── model/           # 数据模型
├── router/          # 路由注册
├── service/         # 业务逻辑层
├── vue-frontend/    # 前端工程
├── testdata/        # 测试数据与压测脚本
└── main.go          # 后端启动入口
```

## 6.2 模块职责说明

### `main.go`

- 仅作为进程入口，调用 `app.New().Run()`，不再手写初始化顺序与信号处理
- 实际装配、启动、优雅停机逻辑收敛在 `app` 包（见 13.5 节）

### `app/`

- 应用生命周期骨架（Bootstrap）
- `App.Run()`：按依赖顺序装配（MySQL → Redis → RabbitMQ → 全局路由器初始化 → HTTP），并在 goroutine 启动 HTTP 服务、主协程阻塞等待退出信号
- `App.Shutdown()`：逆序优雅停机（HTTP → MQ 消费者 → Redis → MySQL），支持 `SIGINT/SIGTERM`

### `router/`

- 按业务域组织接口
- 划分 `/user`、`/AI`、`/image`、`/file`
- 为受保护接口挂载 JWT 中间件

### `controller/`

- 负责参数解析
- 负责返回统一 JSON 结构
- 对流式接口设置 SSE 响应头

### `service/`

- 实现核心业务编排
- 协调 `AIHelperManager`、DAO、基础设施组件
- 处理会话创建、消息发送、RAG 文件上传、图像识别、TTS 查询

### `dao/`

- 封装数据库 CRUD
- 提供用户、会话、消息读取与创建方法

### `model/`

- 定义 `User`、`Session`、`Message` 数据结构
- 作为 GORM 的表模型

### `common/`

- `aihelper/`：AI 助手、模型工厂、模型适配、语义路由器
- `mysql/`：MySQL 初始化与迁移
- `redis/`：Redis 连接、验证码、索引管理
- `rabbitmq/`：异步消息发布与消费
- `rag/`：向量索引与语义检索
- `image/`：图像识别推理逻辑
- `tts/`：百度 TTS 服务适配
- `mcp/`：MCP Server/Client
- `email/`：邮件发送

### `vue-frontend/`

- 登录、注册、菜单、AI 聊天、图像识别页面
- 通过 Axios 与后端通信
- 使用 `fetch + SSE` 处理流式聊天

---

## 7. 后端分层架构

```mermaid
flowchart TB
    A[Router] --> B[Controller]
    B --> C[Service]
    C --> D[DAO]
    D --> E[(MySQL)]

    C --> F[AIHelperManager]
    F --> G[AIHelper]
    G --> H[AIModel]

    C --> I[(Redis)]
    C --> J[(RabbitMQ)]
    J --> K[MQ Consumer]
    K --> E

    C --> L[RAG]
    C --> M[TTS]
    C --> N[ONNX]
    C --> O[MCP]
```

### 7.1 架构特点

- 分层清晰，便于功能扩展
- `Service` 层承担主要编排职责
- 基础设施能力集中在 `common/`
- 聊天链路相对完整，非聊天能力围绕其扩展

### 7.2 当前边界问题

- `service` 层和 `common` 层有一定耦合
- `RAG`、`TTS`、`MCP` 仍然共享主进程，隔离性一般
- 若未来要扩容，内存态会话是主要阻力

---

## 8. 前端架构

## 8.1 页面模块

- `Login.vue`：登录
- `Register.vue`：注册与验证码
- `Menu.vue`：功能入口
- `AIChat.vue`：聊天主界面
- `ImageRecognition.vue`：图片识别界面

## 8.2 前端职责

- 维护登录态 Token
- 路由守卫控制访问权限
- 管理会话列表与消息列表
- 支持普通聊天与流式聊天
- 支持文件上传与 TTS 播放

## 8.3 前端接口代理

开发环境通过 `vue.config.js` 将：

- `/api/*` 代理到 `http://localhost:9090/api/v1/*`

这意味着前后端在开发环境是分离部署、代理联调。

---

## 9. 核心业务流程设计

## 9.1 用户注册登录流程

```mermaid
sequenceDiagram
    participant FE as 前端
    participant API as 后端
    participant Redis as Redis
    participant Mail as 邮件服务
    participant DB as MySQL

    FE->>API: POST /user/captcha
    API->>Redis: 保存验证码
    API->>Mail: 发送验证码邮件

    FE->>API: POST /user/register
    API->>Redis: 校验验证码
    API->>DB: 创建用户
    API-->>FE: 返回 JWT

    FE->>API: POST /user/login
    API->>DB: 校验账号密码
    API-->>FE: 返回 JWT
```

### 流程说明

- 验证码先写 Redis，再发邮件
- 注册成功后立即签发 JWT
- 登录依赖账号密码校验
- 后续受保护接口统一经 JWT 中间件解析用户身份

## 9.2 AI 对话流程

```mermaid
sequenceDiagram
    participant FE as 前端
    participant API as Gin
    participant S as Session Service
    participant M as AIHelperManager
    participant H as AIHelper
    participant MQ as RabbitMQ
    participant DB as MySQL
    participant LLM as 大模型

    FE->>API: 发送聊天请求
    API->>S: 进入聊天服务
    S->>M: 获取或创建 AIHelper
    M-->>S: 返回会话助手
    S->>H: 写入用户消息
    H->>MQ: 发布用户消息
    H->>LLM: 调用模型
    LLM-->>H: 返回 AI 响应
    H->>MQ: 发布 AI 消息
    MQ->>DB: 异步写入消息表
    API-->>FE: 返回响应
```

### 流程说明

- 会话上下文优先保存在内存中
- 消息入库走 RabbitMQ 异步链路
- 数据库存储结果用于历史恢复，而不是实时拼装上下文

## 9.3 流式聊天流程

### 流程说明

- 新建会话时，服务端先创建会话并立即返回 `sessionId`
- 随后进入 SSE 流式输出
- 前端持续拼接 `data:` 数据
- 服务端结束时发送 `[DONE]`

这种方式相对 WebSocket 更简单，适合单向流式内容输出。

### 9.3.1 SSE 与 WebSocket 选型建议

当前项目的流式聊天主链路采用 SSE，这是一个合理且务实的选择。

#### 为什么当前优先选择 SSE

- 当前核心场景是"服务端持续向前端单向输出模型生成内容"
- 前端只需要持续接收 token 或文本片段，不需要复杂双向实时交互
- SSE 基于标准 HTTP，落地简单，前后端调试成本较低
- 对现有 Gin + Vue 架构侵入较小，便于快速实现和维护

换句话说，当前项目的主要需求并不是"实时双向会话控制"，而是"低成本地把模型输出稳定推送到前端"，因此 SSE 与当前业务形态更匹配。

#### SSE 的优势

- 实现简单，协议成本低
- 与现有 HTTP 鉴权、网关、日志体系更容易集成
- 对单向文本流场景足够友好
- 更适合快速交付和低复杂度维护

#### SSE 的局限

- 本质上偏单向通信，前端很难通过同一长连接主动发送控制指令
- 对中断生成、实时调参、状态双向同步等场景支持有限
- 若未来扩展到语音对话、多人协同、复杂工具状态广播，能力会逐渐不足

#### WebSocket 的优势

- 支持真正的双向实时通信
- 更适合承载复杂事件流
- 更适合以下高级交互场景：
  - 用户主动停止生成
  - 流式过程中动态调整参数
  - 工具调用进度实时广播
  - 多端状态同步
  - 语音对话、实时转写、实时播报

#### WebSocket 的代价

- 连接管理更复杂
- 需要补齐心跳、断线重连、会话恢复、连接清理
- 鉴权、限流、网关适配和可观测治理成本更高
- 若当前主要场景仍是单向文本输出，收益未必足以覆盖复杂度

#### 针对 GopherAI 的建议

建议不要立即用 WebSocket 替换当前 SSE，而应采用"保留 SSE 主链路，按需增量引入 WebSocket"的策略。

推荐判断如下：

- 当前阶段
  - 继续使用 SSE 作为聊天流式输出主方案
  - 优先把 SSE 事件协议做规范化
  - 例如统一事件类型：`session_created`、`chunk`、`done`、`error`
- 下一阶段
  - 若出现明显双向实时控制需求，可新增 WebSocket 通道
  - 优先承载控制类消息，而不是立即替换聊天正文流
- 更后阶段
  - 若产品演进为语音助手、多模态工作台、协同式 AI 平台，再评估是否将主流式链路迁移到 WebSocket

#### 推荐演进路径

第一步：继续打磨 SSE

- 统一事件格式
- 规范错误码与结束标志
- 增加断流重试与前端恢复策略

第二步：补充 WebSocket 能力层

- 支持"停止生成"
- 支持状态广播
- 支持工具调用进度回传
- 支持更复杂的前端控制指令

第三步：按业务决定是否迁移主链路

- 如果主要仍是文本问答，SSE 可以长期保留
- 如果进入强实时语音、多工具协作场景，再逐步迁移到 WebSocket

#### 结论

对于当前 `GopherAI` 而言：

- SSE 是当前阶段的更优解
- WebSocket 是下一阶段的扩展选项
- 最合理的路线不是"立刻替换"，而是"先保留 SSE，再在高实时双向场景中引入 WebSocket"

## 9.4 RAG 流程

```mermaid
flowchart LR
    A[用户上传 .md/.txt] --> B[保存到 uploads/用户名]
    B --> C[读取文件内容]
    C --> D[向量化]
    D --> E[写入 Redis 向量索引]

    F[用户提问] --> G[RAG Query]
    G --> H[检索相关文档]
    H --> I[拼接增强 Prompt]
    I --> J[发送给 LLM]
    J --> K[返回答案]
```

### 流程说明

- 每个用户当前只保留一个上传文件
- 上传新文件会删除旧文件与旧索引
- 当前切块策略较简单，基本是整文件或极少块处理

## 9.5 图像识别流程

- 前端上传图片
- 后端读取二进制
- ONNXRuntime 加载模型
- 本地执行推理
- 返回分类结果

## 9.6 TTS 流程

- 前端发起文本转语音
- 后端向百度 TTS 创建任务
- 前端轮询查询任务结果
- 成功后获得语音 URL 并播放

## 9.7 MCP 流程

- 模型先判断是否需要调用工具
- 若需要，则访问本地 MCP Server
- MCP Server 再调用外部工具或第三方服务
- 工具结果回填给模型，生成最终答案

---

## 10. 关键技术组件与依赖关系

## 10.1 AIHelperManager

这是当前架构中的核心枢纽。

职责：

- 管理用户和会话之间的映射关系
- 为每个会话绑定一个 `AIHelper`
- 将聊天上下文以 LRU 缓存形式保存在进程内存
- 支持自动路由模式：当 `modelType=auto` 时，通过三层渐进式语义路由器自动选择最优模型

意义：

- 避免每次请求都从数据库重建完整上下文
- 适合低延迟聊天交互
- 是当前系统"会话记忆"的核心实现
- LRU 容量上限 + 空闲 TTL 回收封住内存无限增长（见 13.7 节）

风险：

- 多实例扩容困难（待 Phase 3 Redis 共享层）
- 单实例内存受 LRU 上限约束，需合理配置 `maxSessions`

## 10.2 AIModelFactory

职责：

- 通过 `modelType` 创建不同模型适配器
- 屏蔽业务层对具体模型 SDK 的感知
- 为未来接入新模型保留扩展点

当前支持：

- `1`：聊天模型（OpenAI/兼容接口）
- `2`：RAG 模型
- `3`：MCP 模型
- `4`：Ollama 模型
- `auto`：自动路由模式（由三层渐进式语义路由器决策）

## 10.3 RabbitMQ

职责：

- 承接聊天消息异步入库
- 将主链路的 DB 写操作延后

收益：

- 降低主请求延迟
- 降低 MySQL 突发写入压力
- 提升聊天场景吞吐能力

代价：

- 持久化变为最终一致
- 增加队列积压、消费失败等运维问题

## 10.4 Redis

职责分两类：

- 业务缓存：验证码
- AI 检索：RAG 向量索引

说明：

- 当前 Redis 既承担传统 KV，又承担向量数据库角色
- 对中小规模项目足够，但长期看职责略重

## 10.5 MySQL

职责：

- 存储用户
- 存储会话
- 存储聊天消息

说明：

- 当前会话表与消息表结构简单
- 消息历史更多是恢复用途，而不是复杂分析用途

## 10.6 MCP Server

职责：

- 为模型提供标准化工具调用能力
- 当前内置天气工具

特点：

- 已具备独立服务雏形
- 但目前仍然依赖本地地址和单工具实现

---

## 11. 数据流转路径

## 11.1 认证数据流

- 用户邮箱 -> 验证码生成 -> Redis
- 邮件发送 -> 用户输入验证码 -> Redis 校验
- 用户注册/登录成功 -> JWT 返回前端
- 前端存储 Token -> 每次请求携带 `Authorization`

## 11.2 会话数据流

- 用户发起会话
- 会话表写入 MySQL
- 会话消息写入内存 `AIHelper`
- 消息异步投递 MQ
- MQ 消费者写入消息表
- 会话首次访问时从消息表惰性加载到对应 `AIHelper`（见 13.6 节）

## 11.3 RAG 数据流

- 文档上传到本地目录
- 文本读取并向量化
- 向量写入 Redis 索引
- 用户问题向量化后进行召回
- 召回结果拼接到 Prompt
- 模型生成答案

## 11.4 图像流

- 图片上传到后端
- 后端内存中完成预处理与推理
- 返回类别名称

## 11.5 TTS 数据流

- 文本提交到百度 TTS
- 百度返回任务 ID
- 后端查询任务状态
- 前端拿到结果 URL 并播放

---

## 12. 系统部署架构

## 12.1 开发环境

### 部署形态

- 前端：本地 `npm run serve`
- 后端：本地 `go run main.go`
- 可选 MCP 服务：本地单独启动
- MySQL / Redis / RabbitMQ：依赖本地或共享中间件

### 特点

- 前后端分离
- 前端通过代理联调
- 配置依赖 `config.toml`
- 模型密钥依赖环境变量

### 开发环境架构图

```mermaid
flowchart LR
    FE[Vue Dev Server :8080] -->|代理 /api| BE[Go Gin :9090]
    BE --> DB[(MySQL)]
    BE --> R[(Redis)]
    BE --> MQ[(RabbitMQ)]
    BE --> MCP[MCP Server :8081]
```

## 12.2 测试环境

当前仓库没有独立的测试环境部署脚本，但 `testdata/` 目录下保留以下测试/压测能力：

- 压测 token 生成工具与 session 预置工具
- 路由批量评估数据集（`router/queries.jsonl`）

说明：

- 测试环境更多依赖人工约定和压测脚本
- 尚未形成标准化测试环境模板

## 12.3 生产环境

当前代码支持生产部署，但自动化交付能力较弱。

### 已具备能力

- 可配置监听地址和端口
- 可配置 MySQL / Redis / RabbitMQ
- 可通过环境变量切换模型 API 参数

### 缺失能力

- 无 `Dockerfile`
- 无 `docker-compose`
- 无 Kubernetes 清单
- 无 CI/CD 流水线
- 无标准化日志、监控、告警方案

### 当前可推断的生产形态

- 一个 Gin 单体服务
- 一个前端静态站点
- 一个可选独立 MCP 服务
- 外部 MySQL、Redis、RabbitMQ

---

## 13. 当前架构的关键决策

## 13.1 以内存会话为中心

### 决策内容

会话上下文不在每次请求中从数据库拉取，而是由 `AIHelperManager` 长驻内存维护。

### 优点

- 响应快
- 适合流式输出
- 适合多轮对话上下文管理

### 缺点

- 横向扩容困难
- 需要重启预热
- 多实例下上下文不共享

## 13.2 聊天消息异步落库

### 决策内容

所有聊天消息先进入内存，再投递 RabbitMQ，由消费者异步写库。

### 优点

- 降低主链路延迟
- 减少数据库写压力
- 适合高频聊天场景

### 缺点

- 增加最终一致性问题
- 增加 MQ 运维复杂度

## 13.3 通过工厂模式管理模型

### 决策内容

统一通过 `modelType` 和工厂模式实例化不同 AI 模型。

### 优点

- 便于扩展
- 降低业务层改造成本
- 支持聊天/RAG/MCP 多模式共存

### 缺点

- 模型配置来源目前不统一
- 某些模型依赖仍有硬编码

## 13.4 使用 SSE 做流式输出

### 优点

- 实现简单
- 前端改造成本低
- 适合单向文本流推送

### 缺点

- 双向通信能力弱
- 长连接治理不如专用网关成熟

## 13.5 应用生命周期与优雅退出（已落地）

### 决策内容

将「依赖装配 → 运行 → 优雅停机」收敛为独立的 `app` 包，`main.go` 仅做 `app.New().Run()` 调用。进程通过 `signal.NotifyContext` 监听 `SIGINT/SIGTERM`，收到信号后按依赖逆序释放资源。

### 改造前的问题

原 `main.go` 采用「顺序初始化 + 主协程直接 `r.Run()` 阻塞」的裸奔模型：

- 主协程被 HTTP 服务（`r.Run` 内部 `http.ListenAndServe`）霸占，没有余力监听退出信号；
- 完全无 `signal.Notify`，进程只能被 `kill` / `Ctrl+C` 硬杀，退出时不释放任何资源；
- MySQL 连接池、Redis、RabbitMQ 连接随进程直接死亡，存在连接泄漏；
- MQ 消费者 `for range` 死循环无取消机制，`DestroyRabbitMQ` 直接 `conn.Close()`，消费中 goroutine 可能 panic / 丢消息；
- 启动顺序存在竞态：`readDataFromDB()` 在 `redis.Init()` 与 `InitRabbitMQ()` 之前执行，而 `AIHelper` 的 `saveFunc` 依赖尚未初始化的 MQ 发布者。

### 改造后设计

- **生命周期骨架**：`App` 结构体封装 `Run()`（装配 → 启动 → 阻塞等信号）与 `Shutdown()`（逆序释放）；
- **HTTP 在后台 goroutine 运行**：`ListenAndServe` 放入 goroutine，主协程专职 `signal.NotifyContext` + `<-ctx.Done()` 等待信号；收到信号后 `server.Shutdown(ctx)` 从主协程反向关闭 HTTP，使后台 goroutine 自然退出（返回 `http.ErrServerClosed`）；
- **三阶段优雅停机**：① `server.Shutdown` 停止接入新请求并等待 in-flight 请求完成 → ② `rabbitmq.ShutdownRabbitMQ` 通过 `channel.Cancel` 停止投递、`WaitGroup` 等待 in-flight 消息落库 → ③ `redis.Close` / `mysql.Close` 回收连接；
- **启动顺序修正**：`mysql → redis → rabbitmq(消费者) → http`，消除竞态；
- **附带可靠性提升**：MQ 消费者由 `autoAck=true`（消费中退出即丢消息）改为 `autoAck=false`，业务成功后才 `msg.Ack(false)`。

### 改造前 vs 改造后

| 维度 | 改造前 | 改造后 |
|---|---|---|
| HTTP 启动 | 主协程 `r.Run()` 直接阻塞 | goroutine 中 `ListenAndServe`，主协程等信号 |
| 信号处理 | 无 | `signal.NotifyContext(SIGINT/SIGTERM)` |
| 退出行为 | 硬杀，不释放资源 | 逆序优雅停机，等待 in-flight 完成 |
| MQ 消费者 | 死循环无取消，`conn.Close` 强杀 | `channel.Cancel` + `WaitGroup` 排空 |
| 资源释放 | 无 `Close()` | `mysql.Close` / `redis.Close` |
| 启动顺序 | 预热早于 MQ 初始化（竞态） | 严格依赖序，无竞态 |
| MQ Ack | `autoAck=true`（丢消息） | 手动 `Ack`（成功才确认） |

### 优点

- 支持 K8s `SIGTERM` 滚动发布，不中断在途请求 / 消息；
- 应用骨架（Bootstrap）清晰分层，启动 / 停机逻辑可测试、可演进；
- 关闭顺序与依赖顺序严格逆向对应，避免「先关依赖、后关使用者」的经典错误。

## 13.6 会话状态外置与惰性加载（Phase 1 已落地）

### 决策内容

将会话历史的加载策略从「启动时全量预热」改为「首次访问时按需惰性加载」，并消除历史查询对内存预热的强依赖。这是「会话状态外置、支撑多实例」路线图（第二阶段）的第一步，刻意选择最小可行改造而非一步到位引入 Redis 共享层。

### 改造前的问题

- 启动时 `readDataFromDB()` 调用 `GetAllMessages` 全表扫描所有消息灌入内存，用户量大时启动极慢、内存暴涨；
- 每条消息都会触发一次 `GetOrCreateAIHelper`（顺带 eager 构建 AIModel），启动成本为 O(全表消息)；
- `GetChatHistory` 在 helper 不在内存时直接返回 `ServerBusy`，导致「历史强依赖内存」与「必须全量预热」形成死循环依赖；
- 会话上下文只在本进程内存，实例重启 / 切换即丢失，无法多实例部署。

### 改造后设计

- **删除启动全量预热**：`app.Run()` 不再调用 `readDataFromDB`，启动复杂度从 O(全表消息) 降为 O(1)；
- **惰性加载 `Hydrate`**：`AIHelper` 新增 `hydrated` 标记与 `Hydrate(ctx)` 方法，`GetOrCreateAIHelper` 在新建 helper 后从 `message.GetMessagesBySessionID` 按会话加载历史；
- **锁外加载**：`Hydrate` 在 `AIHelperManager` 锁之外调用，避免 DB 查询阻塞其他会话的并发创建；
- **幂等保证**：`hydrated` 标记 + double-check，并发下只加载一次；加载仅 `append` 内存、不回写 MQ，避免历史消息被重复发布落库；
- **历史查询回源**：`GetChatHistory` 内存 miss 时改为从 DB 惰性加载，不再直接返回 `ServerBusy`。

### 方案取舍（为什么先做 A 而不是一步到位 C）

评估了三个层次：

- 方案 A（已落地）：惰性加载，单实例即可，启动瓶颈当场消除；
- 方案 B：LRU + 空闲 TTL 本地缓存，封住内存无限增长，仍单实例；
- 方案 C：Redis 共享上下文层 + 本地热缓存，真正支撑多实例水平扩容（终局），但改动面最大、需处理跨实例一致性。

选择先做 A 的理由：

1. **风险收益比最优**——几乎不改变对外语义，单实例即可上线，启动瓶颈当场消除；
2. **依赖关系**——A 是 B/C 的地基，只有先打通惰性加载主链路，LRU 淘汰与 Redis 重载才安全（否则淘汰 / 重载时会丢上下文）；
3. **渐进交付**——A 可独立成 PR 快速合并，B/C 后续分阶段演进，不阻塞业务。

### 已知权衡

- **锁外加载的并发窗口**：极端并发下同一新会话可能被创建两次（后者覆盖前者），但 `hydrated` 标记 + double-check 保证不会重复加载数据，被覆盖的 helper 由 GC 回收，无副作用；
- **单实例限制仍在**：消息经 MQ 异步落库，若某会话被淘汰后再重载，理论上可能漏掉「尚未被消费者写进 DB 的最近几轮」——该窗口留给 Phase 2/3（淘汰前同步 flush，或让 Redis 成为近期状态权威源）。

### 优点

- 启动不再受消息表规模影响，启动时间稳定；
- 内存按访问量自然增长，消除「全量预热」的 OOM 风险雏形；
- 历史查询不再因内存 miss 而失败，语义更健壮；
- 为 Phase 2（LRU 容量治理）与 Phase 3（Redis 共享层 / 多实例）打通了主链路。

## 13.7 会话缓存容量治理：LRU + 空闲回收（Phase 2 已落地）

### 决策内容

在 §13.6 惰性加载主链路之上，引入带容量上限与空闲 TTL 的本地会话缓存治理，封住「内存只增不减」导致的 OOM 风险，使单实例内存可控、可预测。这是「会话状态外置、支撑多实例」路线图（第二阶段）的第二步。

### 改造前的问题

- §13.6 虽消除了启动预热，但会话进入内存后**只增不减**——没有容量上限、也没有回收机制，长尾会话持续累积，单实例内存仍会无限膨胀直至 OOM；
- 淘汰 / 重载若直接把内存消息再回写 MQ，会与消费者重复落库，污染历史数据；
- 消息经 MQ 异步落库，内存状态与 DB 状态存在时间差，淘汰瞬间无法简单判断「哪些已落库」。

### 改造后设计

- **LRU 容量淘汰**：`AIHelperManager` 用 `lru *list.List`（front=MRU, back=LRU）+ 两级 `map[user]map[session]*AIHelper` 维护访问顺序；`touchLocked`/`pushFrontLocked` 在持锁时移动节点，`GetOrCreateAIHelper`/`GetAIHelper` 触达即移到队首；超过 `maxSessions` 时 `lru.Back()` 取队尾 O(1) 淘汰最久未用。
- **空闲 TTL 回收**：`Start()` 起后台 goroutine 跑 `sweep()`，`time.Ticker(idleTimeout/2)` 周期性触发 `evictIdle()`，回收 `idleFor > idleTimeout` 的会话；`Stop()` 通过 `stopCh` 优雅退出。
- **淘汰前 Flush（不丢上下文）**：淘汰走「先 `detachLocked` 摘离（脱离 map+lru，避免并发访问）→ 释放锁 → 锁外 `Flush`」两段式，把内存中尚未落库的消息直接写回 DB。
- **去重账本 `persisted []bool`**：与 `messages` 一一对应，`AddMessage` 追加标记为 `false`、`Hydrate` 加载的历史标记为 `true`；`Flush` 只写 `false` 项且写前即置 `true`，天然避免与 MQ 消费者重复落库。
- **MQ 落库回灌钩子**：`rabbitmq.OnMessagePersisted` 是落库成功后的回调插槽，由 `app.go` 在启动期注入闭包桥接到 `manager.MarkPersisted`，把对应会话最早一条 `false` 翻为 `true`。钩子声明在 `rabbitmq` 包内，避免 `aihelper → rabbitmq → aihelper` 的循环依赖（依赖反转 / 控制反转）。
- **配置化**：`config.SessionCacheConfig { maxSessions, idleTimeoutSec }` 走 TOML，缺省回退 10000 / 30min。
- **生命周期接线**（`app.go`）：启动期接回灌钩子 + `Start()`；停机期先 `Stop()` sweeper 再 `FlushAll(ctx)` 兜底——`FlushAll` 全量遍历当前 map 内会话补写未落库消息（已脱离 map 的会话由 sweeper 自行 Flush，集合互斥、零重复）。
- **扫描优化（空间换时间的零成本版）**：`evictIdle` 利用 LRU 严格按 `lastAccess` 降序的性质，从 `back` 向前扫描，遇到第一个未过期节点即 `break`，平均复杂度从 O(n) 降为 O(k)（k=实际过期数），零额外空间。

### 方案取舍

- **为何不直接「淘汰时再 Save 一次」**：消息落库是异步的（MQ 消费者在后台写），淘汰瞬间该消息「可能已落库、可能还在队列」，无脑回写必然重复插入；故引入 `persisted` 去重账本，只补写账本上的未落库项，且写前即标记，幂等去重。
- **为何用钩子注入而非 `rabbitmq` 直接依赖 `aihelper`**：`aihelper` 已 import `rabbitmq`，反向依赖会形成编译期循环；钩子插槽把「落库事件」的控制权反转给顶层装配点 `app.go`，低层保持纯净可测。
- **为何 `FlushAll` 保留全量遍历**：停机兜底必须保证每条消息落库，全量是正确性必需；且只发生一次，非性能热点，优化它反而可能漏写。

### 已知权衡

- **`MarkPersisted` 依赖单会话 FIFO 顺序**：MQ 单消费者单队列保证消息按发布顺序消费，故「标记最早一条 `false`」正确；前提是所有消息都走 `Save=true`（当前代码确实如此）。若未来引入 `Save=false` 的不落库消息，需额外区分「已发布 / 未发布」状态，否则可能被误标记。
- **极端竞态下的理论重复**：若淘汰瞬间某消息正被消费者插入、同时又被 `Flush` 写出，存在极小概率重复行（无唯一键约束时）。属「异步落库窗口」固有代价，与现有 `Consume` 的 best-effort 容错一致；后续可用唯一键 `OnConflict` 加固。
- **`Touch` 在 `AddMessage` 内调用**：写入即刷新空闲计时，避免活跃会话被 TTL 误回收；代价是每次写入多一次原子写，开销可忽略。

### 优点

- 内存从「只增不减」变为**有上限（LRU 容量）+ 自动回收（空闲 TTL）**，OOM 风险被封住，单实例内存可控可预测；
- 启动复杂度仍是 §13.6 的 O(1)，未引入启动负担；
- 淘汰 / 停机均不丢上下文、不与 MQ 重复落库，语义健壮；
- 多实例化的地基进一步夯实——Phase 3 的 Redis 共享层可在 LRU 之上叠加，本地热缓存 + 远端权威源的分层结构已就绪。

---

## 14. 当前技术难点与问题清单

## 14.1 架构层问题

- 会话状态依赖单进程内存（Phase 2 已加 LRU 容量治理，封住无限增长，见 13.7 节；仍为单实例）
- 多实例部署时无法自然共享上下文（待 Phase 3 Redis 共享层）
- 重启后改为按需惰性加载，不再全量消息扫描（见 13.6 节）

## 14.2 工程化问题

- 缺少容器化与自动化部署文件
- 缺少统一日志、监控、告警能力

## 14.3 配置问题

- 部分配置来自 TOML
- 部分配置来自环境变量
- 部分路径和地址仍硬编码

典型例子：

- 图像模型路径依赖固定目录
- MCP 地址固定为 `localhost:8081`

## 14.4 RAG 问题

- 每用户仅支持一个文件
- 文件切块粒度较粗
- Redis 同时承担缓存与向量库职责

## 14.5 多模态问题

- 图像模型加载路径不够灵活
- TTS 依赖第三方接口，缺少熔断与降级
- MCP 工具集仍然偏小

---

## 15. 目标架构图

目标不是一步到位改成"大微服务"，而是演进到"可扩展、可部署、可观测的模块化平台"。

```mermaid
flowchart LR
    U[用户浏览器] --> CDN[静态站点 / CDN]
    CDN --> GW[API Gateway / Ingress]

    GW --> APP[应用服务层]
    APP --> AUTH[认证服务模块]
    APP --> CHAT[聊天编排模块]
    APP --> RAGS[RAG 服务模块]
    APP --> FILE[文件服务模块]
    APP --> TTS[TTS 服务模块]
    APP --> IMG[图像识别模块]
    APP --> MCPG[MCP 工具网关]

    CHAT --> SESSION[(会话状态存储 Redis)]
    CHAT --> MQ[(消息队列)]
    MQ --> MSG[消息持久化消费者]
    MSG --> MYSQL[(MySQL)]

    RAGS --> VDB[(向量数据库/Redis Vector)]
    FILE --> OSS[对象存储]

    CHAT --> LLM[统一模型网关]
    RAGS --> LLM
    MCPG --> TOOLS[外部工具集合]

    APP --> OBS[日志/指标/追踪]
```

## 15.1 目标架构设计原则

- 业务模块解耦但不盲目拆服务
- 将状态从进程内转移到外部状态存储
- 配置统一化
- 部署标准化
- 模型接入网关化
- 增强观测性与稳定性

## 15.2 目标能力

- 支持多实例部署
- 支持灰度发布
- 支持会话状态共享
- 支持统一文件存储
- 支持更丰富的工具生态
- 支持可观测与异常治理

---

## 16. 改造路线图

## 第一阶段：工程治理与部署标准化

### 目标

先解决"能稳定交付"的问题。

### 工作项

- 增加 `Dockerfile`
- 增加 `docker-compose.yml`
- 统一环境变量与 TOML 配置策略
- 恢复或增强 `config.local.toml` 能力
- 补齐 `README` 中标准部署说明

### 预期收益

- 开发、测试、生产环境一致性更好
- 新成员上手成本更低
- 部署方式从人工变为标准化

## 第二阶段：状态外置与会话治理

### 目标

解决多实例与扩容问题。

### 工作项

- 将会话状态从进程内迁移到 Redis 或专用状态层
- `AIHelperManager` 改为本地缓存 + 外部状态读取模式
- 优化服务启动时的历史恢复机制
- 对消息历史做分页加载或摘要压缩

### 预期收益

- 支持横向扩容
- 降低重启成本
- 降低内存膨胀风险

## 第三阶段：RAG 体系升级

### 目标

提升知识库检索质量和可管理性。

### 工作项

- 文档切块优化
- 支持多文件、多知识库
- 文件存储迁移到对象存储
- 向量索引增加元数据过滤
- 增加知识库管理页面

### 预期收益

- 检索质量更高
- 用户使用体验更好
- RAG 不再依赖"每用户单文件"限制

## 第四阶段：模型与工具平台化

### 目标

将模型和工具调用能力抽象成统一平台能力。

### 工作项

- 抽象统一模型网关
- 将 OpenAI、百炼、Ollama 配置统一
- 扩展 MCP 工具注册与调用机制
- 引入工具调用审计与失败回退

### 预期收益

- 新模型接入更快
- 工具链能力更可控
- 模型侧策略更灵活

## 第五阶段：稳定性与可观测建设

### 目标

从"能跑"升级到"可运维"。

### 工作项

- 增加结构化日志
- 增加链路追踪
- 增加接口指标和告警
- 增加 MQ 堆积监控
- 增加第三方依赖熔断/重试/降级

### 预期收益

- 问题排查效率提升
- 线上风险可控
- 具备持续演进基础

---

## 17. 推荐落地优先级

建议按如下优先级推进：

1. 部署标准化
2. 配置统一化
3. 会话状态外置
4. RAG 结构升级
5. 模型网关与 MCP 平台化
6. 监控告警与稳定性治理

原因如下：

- 当前最大的瓶颈不是功能不足，而是扩容和交付能力不足
- 先补工程基础，再做能力升级，成本更低
- 若直接拆服务，会放大现有配置、状态和可观测问题

---

## 18. 架构总结

`GopherAI` 当前已经具备一个 AI 应用平台的核心能力：

- 完整用户体系（注册/登录/JWT 鉴权）
- 多会话 AI 对话 + SSE 流式输出
- 三层渐进式语义路由（自动选择最优模型）
- 异步写库削峰设计（RabbitMQ）
- 会话惰性加载 + LRU 容量治理（防 OOM）
- 应用优雅退出（支持 K8s 滚动发布）
- RAG、TTS、MCP、图像识别等扩展能力

当前仍处于分层单体架构，下一阶段重点：

- 先标准化部署（Dockerfile、docker-compose）
- 再外置状态（会话状态迁移到 Redis 共享层）
- 再增强 RAG 和模型平台能力
- 最后根据业务规模决定是否拆分独立服务

---

## 19. 后续建议

建议继续补充以下文档：

- `DEPLOYMENT.md`
  - 说明本地、测试、生产部署方式
- `CONFIGURATION.md`
  - 说明所有配置项、环境变量和推荐值
- `ROADMAP.md`
  - 维护版本演进路线
- `RUNBOOK.md`
  - 说明常见故障排查流程

如果需要，我下一步可以继续补：

- `DEPLOYMENT.md`
- `CONFIGURATION.md`
- `docker-compose.yml`
- 根目录 `Dockerfile`
