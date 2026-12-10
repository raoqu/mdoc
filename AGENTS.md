# 项目协作指令

## 每次迭代后构建并安装

- 完成并验证本轮改动后，在项目根目录运行 `./build.sh && ./move.sh`。使用 `build.sh` 默认的 CLI 模式生成包含前端的 `mdoc`。
- `move.sh` 将本次构建的 `mdoc` 安装到 `~/mylab/_scripts/mdoc`。如果该安装路径对应的进程仍在运行，先结束进程并等待退出，再覆盖可执行文件。
- 构建失败时跳过安装，避免用旧产物覆盖现有版本。安装失败时，在交付结果中说明失败原因。

<!-- CODEGRAPH_START -->
## CodeGraph

In repositories indexed by CodeGraph (a `.codegraph/` directory exists at the repo root), reach for it BEFORE grep/find or reading files when you need to understand or locate code:

- **MCP tool** (when available): `codegraph_explore` answers most code questions in one call — the relevant symbols' verbatim source plus the call paths between them, including dynamic-dispatch hops grep can't follow. Name a file or symbol in the query to read its current line-numbered source. If it's listed but deferred, load it by name via tool search.
- **Shell** (always works): `codegraph explore "<symbol names or question>"` prints the same output.

If there is no `.codegraph/` directory, skip CodeGraph entirely — indexing is the user's decision.
<!-- CODEGRAPH_END -->
