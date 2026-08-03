# AgentDock Verify — 项目演示报告

> 面向现场演示的完整脚本。本报告中的每一条命令都是项目里真实可运行的 `make`
> 目标,每一段"预期输出"都来自实际运行结果(非虚构)。演讲者可逐步照做。
>
> 演示环境:macOS / Go 1.22 / Docker + Compose。所有面向观众的命令都通过
> `make` 运行(已内置 macOS 链接器兼容参数)。

---

## 目录

1. [项目概述](#一项目概述)
2. [演示目标](#二演示目标)
3. [详细执行步骤](#三详细执行步骤)
4. [设计亮点说明](#四设计亮点说明)
5. [预期效果总结](#五预期效果总结)
6. [附录 A:演示前置准备清单](#附录-a演示前置准备清单)
7. [附录 B:现场问答准备](#附录-b现场问答准备)

---

## 一、项目概述

### 1.1 一句话定位

**AgentDock Verify 是面向 Eino 编码 Agent 的安全、可恢复、可验证、可回放的托管
运行时(Managed Agent Runtime)。**

### 1.2 它解决的问题

一个"声称把 bug 修好了"的 LLM 编码 Agent,单凭自述是不可信的:

- 它可能在任务中途崩溃,丢失全部状态;
- 两个 worker 可能同时接管同一任务,都去改代码;
- 它可能读写宿主机任意文件;
- 它可能让某个单元测试通过、却悄悄破坏了架构约束;
- 它可能"声称成功"却拿不出可复现的证据;
- 事后你无法回放它到底做了什么。

AgentDock Verify 把"**Agent 声称完成**"替换为"**确定性证据证明完成,且整个
运行过程持久、隔离、可回放**"。

### 1.3 它是什么(能力地图)

```
用户请求 → HarnessSpec(场景)
  → Controller(Reconcile:载入事件 → 归约 → 决策一步 → 持久化 → 执行)
    → Worker(持有 Lease + Fencing Token)
      → Reasoner(Fake | Eino | Replay)   ← Eino 防腐层边界
      → Tool Call → Docker 沙箱(Git worktree,network=none)
      → Verifier(go-test | architecture | diff-scope)  ← 确定性
      → 有界 Repair(≤3 轮) → Verifier
    → Event Store(PostgreSQL,权威状态) + Artifacts
      → OTel Trace + Replay(事件回放 / 执行回放)
```

### 1.4 技术栈

Go 1.22 单体仓库 · PostgreSQL(pgx)· Docker/Compose · Eino(仅限适配层)·
OpenTelemetry v1.28 · Cobra CLI · 标准库 testing + `-race`。

### 1.5 诚实边界(贯穿全程强调)

- **不宣称 exactly-once**:语义是 at-least-once + 幂等动作 + fencing =
  effectively-once(针对可幂等的受限动作);
- **Docker 不等于强多租户隔离**:它是强隔离默认值,不是硬化的多租户边界;
- **CI 不依赖模型凭证**:默认走 Fake/Replay,Live 模型仅可选人工验收。

---

## 二、演示目标

演示结束后,希望观众确信以下五点:

| # | 想让观众相信的结论 | 对应验证的功能点 |
|---|---|---|
| G1 | 运行时状态是**确定的、可持久、可恢复**的 | 纯状态机 + PostgreSQL Event Store + 崩溃恢复 |
| G2 | 多 worker 下任务**不会脑裂**,旧 worker 无法污染状态 | Lease + 单调 Fencing Token + 接管 |
| G3 | Agent 改的代码运行在**一次性隔离沙箱**,原仓库零改动 | Docker 沙箱 + Git worktree + Policy |
| G4 | "完成"由**确定性证据**决定,不是 Agent 自述;修复有界 | Verification Hub + 有界 Repair |
| G5 | 一切**可观测、可回放**,故障可复现,且我们**诚实汇报成本** | Fault 注入 + OTel Trace + Replay + A/B |

一条主线:**编排层薄,运行与验证层厚**——流程不是创新点,深度在于持久化、
恢复、并发接管、隔离执行、确定性验证、故障注入、回放与审计证据。

---

## 三、详细执行步骤

> 总时长约 8–10 分钟(5 分钟精简版见 [docs/demo.md](demo.md))。每一步给出:
> **操作** → **演示目的** → **设计亮点** → **预期输出(真实)**。

### 步骤 0 — 开场与架构(约 45 秒)

**操作**
- 打开 `docs/architecture.md`,展示 1.3 的分层架构图。
- 用手指(或光标)指出:Eino 只占"Reasoner 适配层"一层;其余全部是本运行时。
- 一句话开场:"AI Agent 会说自己做完了。我们把'自述'替换成'确定性证据',
  并让整个运行过程可恢复、可隔离、可回放。"

**演示目的**
- 让观众在看任何代码/命令前,先建立"分层认知地图",知道每个后续步骤落在哪一层。
- 传达核心叙事:**编排薄、运行验证厚**。

**设计亮点**
- **架构设计 / 接口与实现分离**:Eino 被限制在防腐层(Anti-Corruption Layer),
  Controller 从不 import Eino 的 Agent 状态类型,因此 Eino 可被 Fake/Replay 替换
  而运行时零改动。这是"底座思想":框架是可替换的零件,不是地基。

**预期输出**
- 观众能复述:"Eino 只负责模型;生命周期/持久化/隔离/验证都是这个运行时。"

---

### 步骤 1 — 环境自检:`make doctor`(约 20 秒)

**操作**
```bash
make doctor
```

**演示目的**
- 展示项目具备"生产级运维意识":跑之前先体检环境(Go、Docker Daemon、Compose、
  端口、配置文件可解析、必填运行参数)。
- 验证功能点:一键环境预检,退出码即结论。

**设计亮点**
- **用户体验 / 工程严谨**:doctor 明确区分 OK / WARN / FAIL,WARN 不阻塞但会
  提示(如 5432 端口被本机其他 postgres 占用),给出可执行建议。不做"看起来能跑"
  的假设。

**预期输出(真实)**
```
[OK  ] go toolchain     go version go1.22.12 darwin/arm64
[OK  ] docker daemon    server 29.5.2
[OK  ] docker compose   5.1.3
[OK  ] compose config   deployments/docker-compose.yml parses
[WARN] port 5432        in use ...(fine if it is your own postgres)
[OK  ] yaml configs     3 file(s) parse
----------------------------------------------------------------
summary: 6 ok, 1 warn, 0 fail
doctor: OK
```

---

### 步骤 2 — 确定性状态机 + 暂停/恢复:`make demo-fake`(约 45 秒)

**操作**
```bash
make demo-fake
```
- 观众看第一段事件序列,再看下半段 pause/resume。

**演示目的**
- 验证 G1 的基石:运行时的状态是**纯函数归约**出来的,完全确定,无时钟/随机/网络。
- 展示 Pause/Resume 是**持久化的期望状态变更**,不是内存标志——暂停后连续 reconcile
  零副作用,恢复后精确回到暂停前的状态。

**设计亮点**
- **架构设计 / Event Log 是权威状态**:`Reduce(events) -> State` 是纯函数,
  `Decide(state) -> Command` 每周期只决策一步;状态永不被直接写,只能追加事件后重新归约。
- **交互设计**:Pause/Resume/Cancel 表达为 `RunDesiredStateChanged` 事件,天然跨
  进程生效(为后面的崩溃恢复埋下伏笔)。

**预期输出(真实)**
```
event: RunCreated
event: AttemptStarted
event: ReasoningCompleted
event: VerificationPassed
event: RunSucceeded
== pause / resume scenario (state recovery) ==
paused:   status=Paused ... (pre-pause status recorded=Reasoning)
while paused: 5 reconciles, 0 side effects (suppressed=5)
resumed:  status=Reasoning ... (restored to pre-pause status)
demo-fake: OK
```

---

### 步骤 3 —【核心】验证驱动的修复闭环:`make e2e-recorded`(约 60 秒)

**操作**
```bash
make e2e-recorded
```
- 重点让观众看三处:① v1 的 `[verify v1] passed=false` 与结构化证据;
  ② `[repair] decision: Repair`;③ 末尾 `[controller] wired run reached: Succeeded`
  以及 v1/v2 两个不同的 workspace_digest。

**演示目的**
- 验证 G4——本项目**第二核心能力**:单元测试通过 **不等于** 任务完成。
- 传达:一个补丁"单测过了、但架构违规",系统会**拒绝成功**、产出结构化证据、
  触发有界修复,第二版补丁修好后才 Succeeded。
- 强调:发 `VerificationPassed` 的是**真实的 Verification Hub**,经由状态机——
  不是 Agent 自述,也不是桩。

**设计亮点**
- **功能设计 / 确定性 Oracle 优先**:go-test → 架构规则 → diff 范围,优先级明确;
  "完成"只由证据决定。
- **证据绑定与自动失效**:每条证据绑定 `workspace_digest` + `verifier_version`;
  代码一变(digest 变),旧验证自然失效——演示里 v1 digest 失败、v2 digest 通过,
  直观可见。
- **完整性约束**:领域层强制 `RunSucceeded` 非法除非 `Verified`,而 `Verified`
  只能由 `VerificationPassed` 置位——Agent 无法伪造完成。

**预期输出(真实,节选)**
```
[agent] produced patch v1 (handler -> repository, layering violation)
[verify v1] passed=false
   evidence: [error] arch.handler-not-repository @ internal/handler/handler.go ...
[repair] decision: Repair — scheduling repair round 1 of 3
[agent] produced patch v2 (handler -> service, layering fixed)
[verify v2] passed=true
[controller] wired run reached: Succeeded (verifier-decided)
v1 workspace_digest=1868586c274d (failed)
v2 workspace_digest=be82799c273f (passed)
e2e-recorded: OK
```

---

### 步骤 4 — 崩溃恢复:`make demo-recover`(约 45 秒)

> 需要 compose postgres 已启动并迁移(见附录 A)。

**操作**
```bash
make demo-recover
```
- 讲解台词:"创建 run → 推进到中间态 → **停掉 controller、丢弃进程内缓存** →
  换一个全新 controller → 它只靠数据库事件恢复并继续跑完。"

**演示目的**
- 验证 G1 的恢复正确性:**PostgreSQL 是唯一权威状态**,进程内对象只是缓存。
- 传达:恢复不是特殊代码路径——新 controller 走的是**同一条 Reconcile**。

**设计亮点**
- **架构设计 / 恢复与正常执行同路径**:没有影子"resume"逻辑;重启后归约事件日志
  即可继续。
- **数据一致性**:事件 seq 连续(1..5),证明没有半条事件、没有乱序。

**预期输出(真实,节选)**
```
recovered state (rebuilt from event log): status=Reasoning ...
final state: status=Succeeded ...
seq 1 RunCreated ... seq 5 RunSucceeded
seq contiguous: yes (1..5)   final: Succeeded
demo-recover: OK
```

---

### 步骤 5 — 租约接管 + Fencing:`make chaos-worker-kill`(约 45 秒)

**操作**
```bash
make chaos-worker-kill
```
- 重点指出 `[7] worker-A wakes and writes with old token=1 -> store: writer fenced out`。

**演示目的**
- 验证 G2——本项目**最高优先级**能力:多 worker 下不会脑裂。
- 传达:worker A 拿到租约(token 1)→ 被"杀死"→ TTL 过期 → worker B 接管
  (token 2,严格递增)→ A 醒来用旧 token 写入被**事件存储拒绝**→ B 跑完收敛。

**设计亮点**
- **架构设计 / 安全边界**:Fencing Token 单调递增,旧 worker 的 Append 在**数据库
  层**被拒绝(不是应用层劝阻)。事件日志展示每条事件的 writer 与 token,审计可见。
- **诚实语义**:这正是 effectively-once 的落地——不是 exactly-once,而是靠"幂等
  动作 + fencing"防重。

**预期输出(真实,节选)**
```
[2] worker-A acquired lease, fencing_token=1
[4] worker-A is KILLED (stops heartbeating)
[6] worker-B took over, fencing_token=2 (strictly greater)
[7] worker-A wakes and writes with old token=1 -> store: writer fenced out
[8] worker-B drove the run to: status=Succeeded
seq contiguous: true   final: Succeeded   fenced stale writer: yes
```

---

### 步骤 6 — 故障注入 + 遥测:`make e2e-chaos`(约 40 秒)

**操作**
```bash
make e2e-chaos
```
- 强调末行 `metrics (from the real run): ...` ——指标来自**真实驱动的一次 run**,
  不是打印的数字。

**演示目的**
- 验证 G5:四类故障(tool 503 / timeout / invalid result / worker-kill)可确定性
  注入,系统在**有界预算**内反应,不崩溃、不无限循环。
- 传达:故障下行为**可预测**;有界修复真实生效(repair_rounds=3 后 Failed)。

**设计亮点**
- **功能设计 / 确定性故障**:注入按显式 occurrence 触发,可复现、可回放(非随机)。
- **可观测性**:OTel span(内存 recorder,无需 collector)+ §16.4 全套指标,
  且指标由真实 Reconcile 路径写入。

**预期输出(真实,节选)**
```
call 1 repo.read  -> injected tool-invalid-result  reaction: bounded (<=2 retries)
...
wired run terminated at: Failed (bounded repair, no infinite loop)
metrics (from the real run): reconciles=13 verify_fail=4 repair_rounds=3 runs_failed=1 ...
e2e-chaos: OK
```

---

### 步骤 7 — 沙箱隔离:`make demo-sandbox`(约 40 秒)

> 需要 Docker。

**操作**
```bash
make demo-sandbox
```
- 重点指出:开头与结尾两次 `original repo digest` **完全一致**;容器 `uid: 65534`;
  `network egress: ... BLOCKED`;策略拒绝了穿越读取与未知工具。

**演示目的**
- 验证 G3:所有读写测试都在一次性隔离工作区;**原仓库字节级零改动**。
- 传达安全默认:非 root、只读 rootfs、可写工作区、网络关闭、CPU/内存/PID/超时/输出上限。

**设计亮点**
- **安全设计 / 防腐 + 审计**:路径穿越/绝对路径/符号链接逃逸在触碰文件系统前被
  `policy` 拦截,每次拒绝都有审计事件。
- **工程诚实**:开场一句"Docker 不是硬化多租户边界"——不夸大。

**预期输出(真实,节选)**
```
[1] original repo digest: 6d72501d53485e91…
[2] policy denied traversal read -> ... escapes workspace root ...
[3] container uid: 65534 (non-root);  network egress: ... BLOCKED
original repo unchanged: true   git status clean: true
demo-sandbox: OK
```

---

### 步骤 8 — 回放 + 分歧检测:`make e2e-replay`(约 30 秒)

**操作**
```bash
make e2e-replay
```

**演示目的**
- 验证 G5 的可回放:**事件回放是纯归约**,不调用模型/工具;篡改的事件流会被检测
  并**定位到具体事件**。
- 传达"事件回放 vs 执行回放"的区别(计划 §9.3)。

**设计亮点**
- **功能设计 / 可复现**:同一事件流永远归约出同一状态;分歧比较只看归约相关字段
  (忽略 created_at/worker_id 等审计字段),既不漏报也不误报。

**预期输出(真实,节选)**
```
[event replay] re-reduced 5 events -> status=Succeeded (no model/tool called)
[divergence] identical replay: no divergence (as expected)
[divergence] tampered replay detected: divergence at event 3: event_type expected "VerificationPassed", got "VerificationFailed"
e2e-replay: OK
```

---

### 步骤 9 —【收官】诚实的 A/B 实验:`make experiment`(约 40 秒)

**操作**
```bash
make experiment
```
- 强调 `Harness COST` 段落:我们**主动展示成本**,不是只报有利数据。

**演示目的**
- 用量化对比一锤定音:关闭 Harness(信 Agent 自述)会放过 N 个"假成功";开启
  Harness 放过 0 个。
- 传达工程诚实:同时报告 Harness 增加的 reconcile 次数、修复轮数、延迟。

**设计亮点**
- **产品思维 / 工程诚实**:A/B 明确列出代价("must not show only favorable data"),
  这本身就是"生产级设计思想"的体现。

**预期输出(真实,节选)**
```
Harness OFF (trust agent self-report): reported success 7/8, FALSE successes 2  <-- the risk
Harness ON  (verifier-decided):        true success 5/8, false successes 0, blocked 2
Harness COST: extra reconcile cycles 59 / 8 runs, repair rounds 9, + latency
headline: Harness OFF hid 2 false successes; Harness ON let 0 through.
experiment: OK
```

---

### 步骤 10 — 收尾:局限与边界(约 30 秒)

**操作**(纯口述,不跑命令)
- 用一张"诚实清单"收尾:
  1. 不宣称 exactly-once(effectively-once for scoped idempotent actions);
  2. Docker ≠ 硬化多租户边界;
  3. CI 不依赖模型凭证,Live 模型仅可选人工验收;
  4. 内存 OTel recorder 默认,Live Jaeger 可选。

**演示目的**
- 用"知道自己不做什么"来强化"知道自己做对了什么"的可信度。

**设计亮点**
- **设计理念**:边界清晰 = 可信。范围冻结与"明确不做项"从第 0 天就固化。

---

### 可选加演 — 无凭证的录制模式:`make demo-eino-recorded`(约 20 秒)

**操作**
```bash
make demo-eino-recorded
```

**演示目的**
- 证明"没有模型凭证也能完整演示":录制的 cassette 只含**规范化事件**,天然不含
  凭证(CI 有凭证扫描)。

**设计亮点**
- **可复现 + 安全**:provider 无关的录制物,既能重放又不泄密。

---

## 四、设计亮点说明(集中阐述)

> 若时间紧张,可在步骤中穿插;若做技术评审,可作为独立一页深入讲解。

### 4.1 架构设计:编排薄,运行与验证层厚

默认流程只有 `Prepare → Reason → Act → Verify → Repair → Verify → Complete`。
**流程不是创新点**;深度体现在持久化状态、崩溃恢复、并发接管、隔离执行、确定性
验证、故障注入、Trace/Replay、审计证据。这是本项目区别于"又一个 Agent 编排框架"
的根本。

### 4.2 Event Log 是权威状态(底座思想)

- `Reduce` 纯函数、无时钟/随机/网络 → 确定性 → 崩溃恢复与回放"天生正确"。
- 进程内对象只能是缓存;重启后仅依赖数据库事件与持久化 Artifact 恢复。
- **恢复与正常执行同一条 Reconcile 路径**——没有影子逻辑,减少出错面。

### 4.3 一致性语义:诚实的 effectively-once

`at-least-once + 幂等动作(稳定 action_id)+ fencing token = effectively-once`。
每个外部动作先写 `ActionPlanned` 再执行,完成写 `ActionCompleted/Failed`;崩溃后
靠稳定 action_id 去重。**明确拒绝 exactly-once 的营销话术。**

### 4.4 安全设计:纵深防御 + 防腐层

- 沙箱:非 root、只读 rootfs、可写工作区、network=none、CPU/内存/PID/超时/输出上限。
- 策略:路径规范化是唯一"安全路径"定义;穿越/绝对/符号链接逃逸在触碰 FS 前被拒。
- fencing:旧 worker 写入在数据库层被拒。
- 遥测:密钥/DSN/bearer/home 路径在进入 span 前被脱敏,禁用键直接丢弃。
- 每次拒绝都有审计事件。

### 4.5 验证驱动:done 由证据决定

三个确定性 Verifier(go-test / architecture / diff-scope),并行执行,证据绑定
digest+version,代码变更自动失效;Verifier 之间身份不可伪造;有界修复(≤3 轮),
卡住则 Failed / WaitingApproval,绝不无限循环。

### 4.6 接口/实现分离:Eino 防腐层

Eino 只在 `internal/reasoner/eino` 一个包出现(`go list -deps` 可证明 controller
不 import Eino);Reasoner 可在 Fake / Eino / Replay 间切换而运行时零改动。

### 4.7 用户体验与工程诚实

- 一键 `make doctor` 体检;每个 make 目标职责单一、退出码即结论。
- A/B 主动报告成本;每阶段状态报告都有"已知限制"一节;README 明确"不做项"。
- 高风险阶段(3/4/6/7)经过独立只读审查并修复发现的问题——过程本身可信。

---

## 五、预期效果总结

### 5.1 观众应带走的核心价值

1. **可信**:Agent 说完成不算数,确定性证据说完成才算数(G4)。
2. **可靠**:崩溃能恢复、多 worker 不脑裂,靠事件日志 + lease/fencing(G1/G2)。
3. **安全**:改代码在一次性沙箱,原仓库零改动(G3)。
4. **可运维**:故障可复现、运行可回放、指标可观测,且诚实报告成本(G5)。

### 5.2 差异化定位(一句话对比)

- **对比传统 CI**:CI 事后验人写的提交;我们把同样的确定性门禁放进 **Agent 的
  循环内**——不通过就不能 Succeeded,失败就有界修复。
- **对比 AgentOps/追踪工具**:它们观测调用;我们**拥有权威运行状态**(事件日志),
  因此能恢复崩溃、隔离旧 worker、回放整段运行,而不只是画图。
- **对比 Agent 基础设施(含 Eino 自带 Runner)**:Eino 跑 Agent;我们管理这个
  run 的生命周期、持久性、隔离与证据。Eino 是防腐层后一个可替换的 Reasoner。

### 5.3 工程证据总览(可作为结尾定格)

- 8 个阶段全部交付,每阶段有 `docs/status/phase-N.md` 真实验收报告;
- 高风险阶段经独立审查并修复(Phase 3/4 各 1 项 High、Phase 6 1 项 Critical、
  Phase 7 3 项 High);
- 全量默认验收 `doctor / lint / test / test-race / security-test / e2e-* /
  experiment` 全绿;DB+docker 面 `test-integration(含 10 并发/2 worker)/
  test-rebuild-state / test-chaos / sandbox-security-test` 全绿;
- `go mod verify` 通过,go 指令固定 1.22 无漂移;`git diff --check` 干净。

### 5.4 一句话收尾

> "我们没有做又一个 Agent 编排器。我们做的是让 Agent 的产出**可信、可恢复、
> 可隔离、可回放**的那层运行时——并且诚实地告诉你它的边界在哪里。"

---

## 附录 A:演示前置准备清单

**演示前 5 分钟**(准备好、别在台上等):

```bash
# 1. 确认工具链(docker 需在 PATH)
export PATH="/usr/local/bin:$PATH"
make doctor

# 2. 启动数据库并迁移(为 demo-recover / chaos / 沙箱做准备)
docker compose -f deployments/docker-compose.yml up -d postgres
make migrate

# 3. 预热镜像(避免现场拉镜像等待)
docker pull alpine:3.20 >/dev/null 2>&1 || true

# 4. 干跑一遍无 DB 的核心命令(确保终端窗口宽度足够)
make demo-fake
make e2e-recorded
```

**不需要模型凭证**:步骤 2/3/6/8/9 全部无凭证运行。步骤 4/5/7 需要 Docker+DB。

**窗口建议**:终端宽度 ≥ 100 列,字号调大;事件序列/证据行不要折行。

**降级预案**:若现场 Docker 不可用,跳过步骤 4/5/7,用步骤 2/3/6/8/9 也能覆盖
G1/G4/G5;并口头说明恢复/沙箱有对应集成测试(`make test-integration`、
`make sandbox-security-test`)。

---

## 附录 B:现场问答准备(高频面试问题 → 一句话答案)

| 提问 | 一句话回答 |
|---|---|
| Eino 已有 Runner/Interrupt,为什么还要这个运行时? | Eino 跑 Agent;我们管这个 run 的生命周期、持久化、隔离与证据。Eino 是可替换的 Reasoner。 |
| Event Log 为什么是权威状态? | 纯归约→确定性→崩溃恢复与回放天生正确;进程内对象只是缓存。 |
| Reconcile 和普通 while 循环差别? | 每周期"载入→归约→只决策一步→持久化意图→执行→持久化结果",可中断可恢复,恢复走同一路径。 |
| Tool 执行完成但 Completion 事件没落库就崩了怎么办? | 稳定 action_id + 幂等 append:重放同一决策被去重,不重复副作用。 |
| 为什么不说 exactly-once? | 因为真实世界做不到;我们诚实地说 effectively-once(幂等+fencing)。 |
| Lease 为什么还要 Fencing Token? | 租约防"同时",fencing 防"旧 worker 醒来写入";旧 token 在 DB 层被拒。 |
| 为什么用 Docker 而不是只用 wazero? | 要跑真实 `go test` 等任意工具链,wazero 只能跑纯函数;但 Docker 边界我们不夸大。 |
| Docker 沙箱安全边界在哪? | 非 root/只读 rootfs/network=none/资源上限;不含内核逃逸;不是硬化多租户。 |
| 如何阻止 Agent 伪造 Verifier 证据? | 领域层强制 RunSucceeded 需 Verified,而 Verified 只能由真实 Verifier 的 VerificationPassed 置位;Hub 内证据身份不可伪造。 |
| 为什么单测通过仍不算完成? | 单测过但架构违规就是反例;演示 `make e2e-recorded` 现场可见。 |
| Event Replay 和 Cassette Replay 区别? | 前者是对持久事实的纯归约(不调模型/工具);后者用录制的规范化事件重放推理(也不调真实模型)。 |
| Replay 出现 Divergence 怎么定位? | `CompareEventStreams` 逐事件比较归约相关字段,报出首个分歧的 index/field。 |
| Harness 带来哪些额外成本? | `make experiment` 直接给出:额外 reconcile、修复轮数、延迟,还有沙箱启动开销。 |
| 扩展到 K8s / 多租户要换什么? | 换 Sandbox 实现(gVisor/Kata/VM)、加租户身份与配额、Lease 换分布式协调;运行时接口不变。 |
| 哪些能力只是原型,哪些通过了故障测试? | Lease/Fencing/恢复/沙箱/Verifier 有集成+chaos 测试;Live 模型链路是可选人工验收;每阶段"已知限制"如实标注。 |
