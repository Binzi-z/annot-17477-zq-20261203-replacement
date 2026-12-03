# 离线基线验收审查器（baseline-reviewer）

面向「机房一批虚构 Windows 终端基线变更」的**离线**验收审查器。输入只有合成数据：

- 合成设备清单（主机名 + 设备代/重装代 + 分组迁移）；
- 磁盘加密、应用控制、审计开关三类**只读导出**（状态块）；
- 声明的安全基线（按设备组、版本、生效范围，含两级 tier 叠加）；
- 同批变更回执（到达顺序不可信，只承认依赖与回执条件）；
- 可选的已签出验收结论与回执撤销记录。

程序只核对合成配置与验收证据：**不访问网络、不检查真实终端、无第三方依赖**（仅 Go 标准库）。

## 快速开始

```powershell
# 全量测试（含独立全排列 oracle 交叉核对、四场景专项、增量等价、大夹具计数）
go test ./... -count=1

# 独立全排列/状态穷举核对内置小场景 + 撤销早于补录序列
go run ./cmd/reviewer verify

# 审查内置合成批次（覆盖全部结论类型、同名重装、迁移、半回滚、排序敏感、撤销冻结）
go run ./cmd/reviewer demo

# 大夹具：120 台设备 / 132 设备代，撤销一份回执并输出实际重核计数
go run ./cmd/reviewer big

# 审查任意输入束（单 JSON 或目录）；也可直接审查任务自带的紧凑样例
go run ./cmd/reviewer analyze task/sample.json
go run ./cmd/reviewer analyze ./my-bundle --out report.json
```

输出：默认人类可读摘要；`--json` 输出 JSON 报告到 stdout；`--out report.json` 写 JSON 报告并打印摘要；`--strict` 在存在 error 级发现时退出码 3。

## 命令

| 命令 | 作用 |
|---|---|
| `analyze <path>` | 审查 bundle `.json` 文件，或目录（优先 `bundle.json`；否则装配 `devices.json`/`baselines.json`/`baseline.json`/`receipts.json`/`blocks.json`/`exports.json`/`exports/*.json`/`signed.json`/`revocations.json`） |
| `demo` | 审查内嵌 `internal/fixture/testdata/batch/bundle.json`，并对其中撤销做增量台账重放 |
| `verify` | 对 5 个内嵌小场景运行**独立全排列 oracle** 并逐单元比对分类；脚本化执行「撤销 CP-BAD → 补录 CP-GOOD」两步序列 |
| `big [--devices N]` | 确定性生成大夹具，初始全量审查后撤销 `CP-BIG-0007-g1`，输出实际重核的回执/设备代/状态块数，并校验增量结果与全量重算逐单元等价 |

## 核心语义

### 1. 身份：设备代（generation）优先于主机名

- 设备有稳定 `name`；重装产生新的 `generation`（`seq` + 可选 `id`/`install_id`），规范身份为 `<name>#g<seq>`（或显式 `gen`）。
- 回执与状态块一律绑定 `gen`；**同名重装的两代证据绝不混用**。
- 分组迁移由 `group_move` 回执表达，代上保留 `group_history`；迁移前证据按旧组基线判定，迁移后按新组基线判定。
- 回滚的前置检查点若属于另一设备代，直接产生 `rollback_cross_generation` 错误发现，且该回滚不能为当前代恢复任何控制。

### 2. 基线：组 × 版本 × 范围 × 两级 tier

`BaselineDoc` 键为 `id`，属性 `tier`（`org` 上级全局级 / `group` 设备组级）、`group`（org 级为空）、`revision`、`scope`（`all`/`terminal`/…）。

- 切换回执 `baseline_switch` 携带原子的 `activations` 列表；一条回执可**同时**切换 org 与 group 两级版本（「两级基线同时切换」），重放中该事件原子生效，不会出现「只切一级」的中间判定。
- 某评价点的有效需求 = 当前激活的 org 文档与 group 文档按 `(control,item)` 合并，**group 级覆盖 org 级**；`scope` 不匹配的文档不生效。
- 事件可用 `baseline_refs` 钉住判定所用文档（过程证据通常钉在其所属阶段版本）；未钉住时按该事件在排序中的位置解析激活态——这正是排序敏感性的来源之一。
- 需求操作符：`eq/ne/truthy/in/ge/le`，数值按 JSON 数值归一比较；可选 `min_control_version` 按数字段比较（`de-3.1` 与 `3.1` 可比）。

### 3. 证据：只读导出块是事实，回执主张不是证明

- `Block`（来自三类导出）携带 `items` 观测值与 `control_version`，通过 `attached_receipt` 或回执 `evidence` 关联到评价点；无附件的块作为批次末端导出快照。
- 回执里的 `state`/`enabled` 只是**主张**：没有对应只读块时，该点判 `unproven`（证据不足），不会被当成合规。
- 状态证据允许只覆盖部分条目：缺项 → `missing`；值违反 → `failed`；版本 attestation 缺失/过低 → `version_missing`（缺口）或 `failed`。

### 4. 排序空间与三（+一）分类

同批回执到达顺序无关。有效排序 = 满足依赖边（`depends_on`）与回滚条件边（`sourceCheckpoint → rollback`）的全部拓扑序。

引擎不做全局排列，而是对每个验收单元 `(gen, control)` 投影出相关事件（本代事件 + 覆盖该代分组的切换/迁移事件），用全局依赖传递闭包得到投影偏序，枚举其全部线性扩展并逐序重放。每序产出轨迹结论：

- 任一点 `failed` → 该序 `non_compliant`；
- 否则任一点 `unproven` → 该序 `insufficient`；
- 全部点 `ok` → 该序 `compliant`。

聚合所有有效排序：

| 分类 | 条件 | 含义 |
|---|---|---|
| `always_compliant` | 所有有效排序均 `compliant` | 变更/失败回滚/再发布全过程始终符合基线 |
| `order_sensitive` | 存在 `compliant` 序且存在 `non_compliant`/`insufficient` 序 | 结论受回执排序影响，报告给出各分支见证序与分歧点 |
| `insufficient_evidence` | 所有排序都无法形成完整证明链 | 证据不足（含半次回滚缺口、部分导出、缺检查点） |
| `non_compliant` | 没有任何合规序且存在 `failed` | 合成证据已证实违规 |

每个结论输出：`gen`（设备代）、`control`、`control_versions`、`support.receipt_ids` / `support.block_ids`（可独立核查的支撑集合）、各结果分支的 `witness_order` 与逐点 `checks`、枚举扩展数。

### 5. 回滚门：只能恢复前置检查点已证实的控制

`rollback` 命名 `sourceCheckpoint`。重放时先静态判定检查点对每个控制是否**已证实**（有完整导出块且满足检查点自身基线的全部需求）：

- 检查点证实的控制：回滚点复用检查点块，按回滚点所处基线上下文重新判定；
- 检查点未证实的控制（如检查点只导出了磁盘加密与应用控制、缺审计行）：回滚对该控制判 `unproven`，并在点上记录 `checkpoint_missing_controls`——即「半次回滚」；
- 检查点缺失/已撤销/跨代：回滚点直接 `unproven` 并产出 error 发现。

### 6. 签出冻结与撤销增量重算

- `signed` 中的验收结论是**签出当时视图**：台账操作从不改写它们；报告原样回显，并对受影响签出给出 `signed_view_drift`（冻结分类 vs 当前分类）。
- 撤销回执时，`review.DependentsClosure` 沿 `before→after` 边求**前向依赖闭包**（撤销检查点只波及引用它的回滚与再发布，不会波及上游变更/共享开关），再展开为受影响 `UnitKey`（切换回执展开到其覆盖分组的全部代×控制）。
- `ledger.Ledger.Revoke/AddReceipt` 只对受影响单元调用 `AnalyzeUnits`；未受影响结论保留原指针。`Delta` 输出实际重核的去重回执/状态块/设备代 ID 与计数、受影响分组、前后分类、签出漂移。
- `Ledger.VerifyEquivalence()` 另跑一次全量 `Analyze` 逐单元比对，证明增量切片精确（`big`/`verify`/测试均执行）。

## 内置核对场景（`internal/fixture/testdata/scenarios/`）

| 文件 | 覆盖点 | 全排列数 / 有效序 | 期望关键结论 |
|---|---|---|---|
| `reinstall-migration.json` | 同名重装两代隔离 + hall→finance 分组迁移、基线随组切换 | 120 / 60 | `T-REINSTALL#g1`、`#g2` 磁盘均 always 且支撑集合不相交；`T-MIGRATE#g1` 磁盘 always，前后点分别用 `bl-hall-v1`/`bl-fin-v1` |
| `revoke-before-backfill.json` | 撤销早于补录的中间视图 + 冻结签出 | 活跃回执 0（CP-BAD 已撤销） | `T-RB#g1/audit` insufficient；`ACC-OLD-1` 保持 always 冻结 |
| `half-rollback.json` | 半次回滚：检查点仅证实 2/3 控制 | 720 / 60 | `T-HR#g1` 磁盘/应用 always、审计 insufficient（回滚门原因可见）；完整检查点的 `T-HR2#g1` 三控全 always |
| `dual-baseline-switch.json` | org+group 两级基线一条回执同时切换、旧/新双档合并判定、无混合 tier 上下文 | 24 / 6 | 三控全 always；测试另将新组 `mode` 证据改违例，引擎与 oracle 均判 `non_compliant` |
| `order-sensitive.json` | 回滚点未钉基线且与切换无依赖，两种有效排序结论相反 | 120 / 30 | `T-ORD#g1/audit` = order_sensitive（10 个合规序 / 20 个违规序，分歧于 `RB-OS` 与 `SW-OS` 的相对位置） |

`go test ./internal/review/` 中的 `TestScenarioCrossCheck` 用 `internal/oracle`（Heap 全排列 + 独立重放与求值，只共享 `model`）对以上每个束逐单元比对分类；`internal/oracle/oracle_test.go` 额外锁定排序分支计数；`internal/ledger/ledger_test.go` 覆盖两步序列、签出冻结、指针复用、大夹具计数与等价、共享开关撤销的整组波及。

## 大夹具实测数字（`reviewer big`，确定性生成，无随机）

`--devices 120`：设备 120、设备代 **132**（12 台同名重装第二代 + 17 个 hall/其他组→finance 迁移代）、回执 **548**、状态块 **1188**、控制单元 **396**；初始 396 个单元全部 `always_compliant`。

撤销 `CP-BIG-0007-g1`（finance 组某代的前置检查点）后增量重算实际范围：

- 受影响控制单元 **3**（该代 × 三控制），受影响分组 `[finance]`；
- 实际重核回执 **4**：`CHG-/RB-/RP-BIG-0007-g1` + 上下文开关 `SW-FINANCE`（被撤销的 CP 不在活跃图中）；
- 实际重核设备代 **1**：`BIG-0007#g1`；
- 实际重核状态块 **6**：该代 CHG 与 RP 的各 3 块（CP 的 3 块随撤销不再作为证据被重核）；
- 3 个单元 `always_compliant → insufficient_evidence`（回滚失去已证实检查点）；
- 增量结果与全量重算 **逐单元等价：true**。

撤销共享开关 `SW-HALL` 时（`TestRevokeSharedSwitchRecomputesWholeGroup`）影响面正确扩大为全部 hall 设备代 ×3，证明「按设备分组重算」。

## 输入 JSON 速查（富形态）

```json
{
  "devices": [
    {"name": "PC-01", "scope": "terminal", "group": "hall",
     "generations": [
       {"seq": 1, "id": "PC-01#g1", "install_id": "inst-a", "group": "hall",
        "group_history": [{"group": "hall"}, {"group": "finance", "since_receipt": "MOVE-1"}]}
     ]}
  ],
  "baseline_initial": [
    {"tier": "org", "group": "", "revision": "org-v1"},
    {"tier": "group", "group": "hall", "revision": "v1"}
  ],
  "baselines": [
    {"id": "bl-org-v2", "tier": "org", "group": "", "revision": "org-v2", "scope": "terminal",
     "requirements": [{"control": "disk_encryption", "item": "cipher", "op": "eq", "value": "AES-256"}]},
    {"id": "bl-hall-v2", "tier": "group", "group": "hall", "revision": "v2", "scope": "terminal",
     "requirements": [
       {"control": "app_control", "item": "mode", "op": "eq", "value": "enforce"},
       {"control": "audit", "item": "log_level", "op": "eq", "value": "full",
        "min_control_version": "2.0"}
     ]}
  ],
  "receipts": [
    {"id": "SW-1", "kind": "baseline_switch",
     "activations": [{"tier": "org", "revision": "org-v2"}, {"tier": "group", "group": "hall", "revision": "v2"}]},
    {"id": "CHG-1", "kind": "change", "gen": "PC-01#g1", "controls": ["disk_encryption","app_control","audit"],
     "depends_on": ["SW-1"], "baseline_refs": ["bl-org-v2","bl-hall-v2"], "control_version": "policy-v2",
     "evidence": ["B-DE-1"]},
    {"id": "CP-1", "kind": "checkpoint", "gen": "PC-01#g1", "controls": ["disk_encryption","app_control","audit"],
     "baseline_refs": ["bl-hall-v1"]},
    {"id": "RB-1", "kind": "rollback", "gen": "PC-01#g1", "controls": ["disk_encryption","app_control","audit"],
     "sourceCheckpoint": "CP-1", "depends_on": ["CP-1"], "baseline_refs": ["bl-hall-v1"]},
    {"id": "RP-1", "kind": "republish", "gen": "PC-01#g1", "controls": ["disk_encryption","app_control","audit"],
     "depends_on": ["RB-1"], "baseline_refs": ["bl-hall-v2"]},
    {"id": "MOVE-1", "kind": "group_move", "gen": "PC-01#g1", "to_group": "finance"}
  ],
  "blocks": [
    {"id": "B-DE-1", "export": "disk_encryption", "gen": "PC-01#g1", "control": "disk_encryption",
     "group": "hall", "control_version": "de-v2", "attached_receipt": "CHG-1",
     "items": {"encryption_enabled": true, "cipher": "AES-256"}}
  ],
  "revocations": [{"receipt_id": "CP-X", "revoked_at": "2026-12-04T08:00:00Z", "reason": "erroneous"}],
  "signed": [
    {"id": "ACC-1", "gen": "PC-01#g1", "control": "audit", "classification": "always_compliant",
     "control_versions": ["au-v2"], "receipt_ids": ["CHG-1","CP-1","RB-1","RP-1"], "block_ids": ["B-AU-1"],
     "signed_at": "2026-12-01T09:00:00Z", "signed_by": "acceptance-bot", "view_digest": "sha256:..."}
  ]
}
```

紧凑形态（`task/sample.json`）同样可直接审查：`devices: [{name, generation}]`、`baseline: {group, revision, required:[controls]}`、回执用 `deviceGeneration`/`control`/`enabled`/`sourceCheckpoint`；加载器会展开为富模型并给出 `compact_baseline_expanded` 发现。注意紧凑样例没有任何只读导出块且回滚指向不存在的检查点，因此结论全部为证据不足——审查器不会把回执自述当成合规证据。

## 代码布局

```
cmd/reviewer/            CLI（analyze/demo/verify/big）+ 文本/JSON 报告
internal/model/          输入/输出类型、UnitKey、Bundle 身份与集合派生
internal/load/           JSON/目录加载、紧凑形态归一化、数据质量发现
internal/review/         基线解析与求值、排序投影枚举重放引擎、影响闭包
internal/oracle/         独立 Heap 全排列穷举 oracle（只依赖 model）
internal/ledger/         签出冻结视图、撤销/补录增量重算、等价校验
internal/fixture/        embed 的 5 个小场景 + batch 束 + 确定性大夹具/序列构造
```

## 边界与设计说明

- 枚举有每单元 200 000 扩展上限（`MaxExtensionsPerUnit`）与 oracle 100 万排列上限；触顶会显式标记 `capped`，不会冒充穷举。内置夹具远低于上限。
- 回执的 `arrival_order` 字段被刻意忽略：到达顺序不构成因果约束，排序只由依赖与回执条件决定。
- 审查器只做合成配置与证据的逻辑核对；所有「设备」「回执」「导出」均为夹具虚构数据。
