---
name: jevlint
description: 用 Jevlint 运行自然语言代码检查、编写或调试 .jevlint.json 规则、用 jevlint eval 验证正反样例，或管理共享规则包。用户提到 Jevlint、jevlint-evals.json、规则误报或漏报时使用。
---

# Jevlint

Jevlint 用 Tree-sitter 提取函数、类型、注释等代码单元，再让配置的决策服务判断每个单元是否符合自然语言规则。把结果当成审查线索：查看告警对应的源码和上下文后再修改，不把模型判断当成证明。格式化和类型检查仍用项目原有工具。

## 开始检查

1. 确认可用的命令。已安装时用 `jevlint version`；在 Jevlint 源码仓库根目录可用 `go run ./cmd/jevlint version`，或用 `go build -o /tmp/jevlint ./cmd/jevlint` 生成本地二进制。从源码构建需要 Go 1.26、CGO 和 C 编译器。安装方式见 [README](../../README.md#install)。
2. 在待检查项目根目录读取已有配置。默认优先读 `.jevlint.json`，其次读旧名 `jevlint.json`；只有在两者都不存在时才建议运行 `jevlint init`。初始化只生成起步配置，还要添加规则或安装规则包。`--config PATH` 指向其他配置时，其所在目录是扫描根目录。只有旧配置时，默认运行 `doctor` 会把它改名为 `.jevlint.json`。
3. 确认允许把提取的源码和文件元数据发给所选后端；规则启用 `context` 时，请求还会带上相关源码作为证据。通过环境变量提供凭据。未指定 `JEVLINT_PROVIDER` 时，默认使用 TypeSafe（`TYPESAFE_API_KEY`）；如果只设置了 `OPENAI_API_KEY`、未设置 `TYPESAFE_API_KEY`，则自动选择 OpenAI。若要明确指定后端，请设置 `JEVLINT_PROVIDER`。各后端的凭据和配置见 [后端配置](../../README.md#providers)。不要把密钥写进配置、文档或日志。
4. 运行 `jevlint doctor --offline --json` 检查配置和凭据设置；`--offline` 仍要求凭据，但不请求服务，也不能证明密钥有效。需要验证服务连通性和密钥时，运行不带 `--offline` 的 `jevlint doctor`。
5. 从小范围开始，收集文件、行号、规则 ID 和置信度，再根据任务扩大扫描范围。

```sh
jevlint check --format json path/to/file.go
jevlint check --changed --format json
jevlint check .
```

`--changed` 在 Git 项目里选择暂存、未暂存和未跟踪的文件，检查的是选中文件里的适用代码单元，不限于改动行。`check` 返回 `0` 表示没有报告违规，`1` 表示有违规，`2` 表示配置、参数或运行错误。在脚本里需要保留这三个退出码时，直接运行二进制，不要用 `go run` 包装；也不要把退出码 `1` 当成命令没有执行成功。

## 编写和验证规则

先选语言和代码单元，再定义一条具体、可观察的行为。把确实应通过的边界条件写进 `exceptions`。用 `include` 和 `exclude` 限制需要检查的路径，避免模型判断与规则无关的代码。以下是一个最小配置，规则 ID 与仓库的示例匹配：

```json
{
  "languages": { "go": {} },
  "rules": [
    {
      "id": "database-joins",
      "description": "Join related database records in the database instead of matching them in application code.",
      "kinds": ["function"],
      "severity": "warning",
      "exceptions": ["The records come from different databases."]
    }
  ]
}
```

- `minConfidence` 是违规的报告门槛，不是规则准确率；规则值覆盖全局值。先看误判样例，不要只靠提高门槛把告警藏起来。
- `allowSkip` 用于规则不适用的单元；`allowAbstain` 用于规则适用但证据不足的单元。
- 只在判断确实需要时开启 `context`（如 `callees` 或 `relatedTypes`）。关系无法解析时不会猜测；不要依赖它做跨函数数据流分析。
- `localize` 会在函数或类型失败后对子区域再发请求。只有需要细化告警位置时才加。完整字段和 Tree-sitter 查询配置见 [规则参考](../../README.md#rules)。

修改规则时，至少为每个要验证的边界准备预期通过和预期失败的样例。`jevlint-evals.json` 默认和项目配置同目录；使用 `--evals PATH` 可以指定另一个文件。样例路径相对于 eval 文件。以下路径在 Jevlint 仓库根目录有效：

```json
{
  "version": 1,
  "cases": [
    { "rule": "database-joins", "file": "examples/rules/database-joins/good/example.go", "expect": "pass" },
    { "rule": "database-joins", "file": "examples/rules/database-joins/bad/example.go", "expect": "fail" }
  ]
}
```

```sh
jevlint eval --rule database-joins --format json --verbose
```

`eval` 不使用规则的 `include` 和 `exclude`，但仍要求样例中有适用的代码单元，并遵守置信度门槛。如果没有达到门槛的失败，但存在低于门槛的失败，或没有任何单元明确通过，样例是 `inconclusive`，不会算作通过。退出码 `0` 表示全部符合预期，`1` 表示有不匹配或无法判定的样例，`2` 表示配置、解析或服务错误。用 `--verbose` 查看逐单元的结果，定位误报或漏报。

## 使用规则包

用 `jevlint plugin install SOURCE` 安装；`SOURCE` 可以是受信任的 GitHub 树 URL，或形如 `/path/to/git-repo#rules/subdir` 的本地 Git 来源。安装会把提交 SHA 写入项目配置；审查这个固定版本及规则内容后再使用。用 `jevlint plugin list` 查看已安装的包。要运行包里的评估用例，显式加 `jevlint eval --packs`。包结构和发布步骤见 [规则包参考](../../README.md#packs)及[仓库样例](../../examples/packs/database-joins)。

## 排查和交付

- **没有报告违规**：先确认配置中确实有规则、语言预设能识别目标扩展名、路径和 `kinds` 能匹配，以及门槛没有过滤结果。退出码 `0` 本身不证明检查到了目标代码。
- **结果疑似过期**：对同一范围加 `--refresh-cache` 重新请求，尤其是服务端换了模型版本但模型名没变时。不要默认清空整项目缓存。
- **服务错误**：先用 `doctor` 定位。必要时用 `JEVLINT_DEBUG=1`；调试输出包含请求载荷和响应，可能带源码，不要直接发布。
- **报告结果**：区分违规、评估不匹配和执行失败；注明命令、范围、规则 ID，以及哪些结果需要人工复核。没运行在线评估时，明确说明。
