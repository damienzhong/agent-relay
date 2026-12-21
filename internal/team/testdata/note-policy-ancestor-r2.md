工作项来源：PR #72

送验版本：8600211f82e4f9cf824c4100d6cf5616e6b5e425

验收依据：本条消息「要做的」四条（2026-12-21 产品负责人）

轮次：2

交付物：P1 删除命令里带通配符，且通配符前面的固定部分是工作区本身或它的上级文件夹时（例如 rm -rf ../*、rm -rf ../a*、cd .. && rm -rf app*、rm -rf ~/*、rm -rf <上级>/*），也命中 ask.delete-ancestor，「删除」开关打开时照样先问；工作区里面的通配符（rm -rf ./build/*、rm -rf ./*）行为不变；补测试
交付物：P2 删除路径带变量（$DIR、$(pwd)/..）保持现状，在 docs/user-guide.md 的已知边界里写一句
交付物：P3 internal/setup/catalog.go 引导页「AI 能做什么」的「先问你」清单补上这两类（删除工作区或它的上级文件夹、丢弃别的仓库的改动），按 docs/development.md 重截受影响的 setup 截图
交付物：第 1 轮已通过的四条和三条补充决定保持不变

# 送验单 · 危险的删除和 git 操作先问主人 · 第 2 轮

- 仓库：`/Users/mingzhong/workspace/agent-relay`
- 分支：`fix/policy-ancestor-and-git-other-repo`，基于 main `d9908067bce2bbf8fbb43d4615f341ba1c496d21`
- PR：https://github.com/damienzhong/agent-relay/pull/72（未合并）
- 第 1 轮：送验版本 `d7214320e0be1076658476077ed1cd4b68df6d7d`，结论「通过」，报告 `/Users/mingzhong/workspace/.kiro-out/agentrelay-handoff/agentrelay/T-1/r1/report-a1.md`。本轮处理的是其中第 3 节「问题记录」的 P1–P3。
- 本轮只有一个新提交，`d7214320..8600211f`。
- 验收依据：第 1 轮的「要做的」四条，加上 2026-12-21 产品负责人对 P1–P3 的决定，也就是上面的「交付物」各行。

## 改了什么

**P1（修）**：`internal/policy/eval.go` 的 `ancestorDelete` 新增了对通配符的判断，用到新函数 `beforeWildcard`。

- 判断方法：取删除路径里第一个带通配符的段（`*`、`?`、`[`，以及花括号展开 `{`），看它前面的固定目录。这个目录如果包含工作区（是工作区的上级），就命中 `ask.delete-ancestor`。
- 固定目录按两种形式判断：整理后的写法，以及解开软链接后的真实路径。
- 适用范围：`rm`、`mv` 的源、文件工具的删除，以及 `find <起点> -delete` 的起点。
- 「删除」开关和其他「直接做」开关全开时，这条照样先问。团队任务里照样拒绝，团队判定的代码没改。
- 不变：固定目录是工作区本身或在工作区里面时，通配符只匹配工作区里的东西，照常直接做，例如 `./*`、`*`、`./build/*`、`<工作区>/*`、`../app/*`。

**P2（不修）**：删除路径带变量的行为没改。`docs/user-guide.md`「和 IDE 一样」一节的「要知道的」里加了一句：删除路径带变量（`rm -rf $DIR`、`rm -rf $(pwd)/..`）认不出，会直接做。同一节的「先问你」清单也写进了通配符的例子。

**P3（修）**：引导页「AI 能做什么」这一屏的「先问你」清单在两个地方，都补上了「丢弃别的仓库的改动」和「删除工作区本身或它的上级文件夹」。

- `internal/setup/catalog.go`：`stepRules` 的「详细信息」。
- `internal/setup/web/parts.js`：`rules` 组件里写死的列表。

截图方面没有重截任何图。原因是现在的引导流程不显示这一屏：

- 流程是 `wizardOrder = StageEnv, StageChat, StageTry`（`internal/setup/steps_env.go`）。
- 这一屏属于 `StageWS`，只会出现在旧的阶段列表 `stageOrder` 里，`View()` 不用它。第一屏确认时还会把 `ws-rule` 直接标成已读。
- 三张 `docs/images/setup-*.png` 分别是确认、连上 Lark、发消息试试，都不含这一屏。

请验收核对这个判断。

另外修了一个测试时序问题：`internal/scheduler/loose_test.go` 的 `TestLooseAsksAncestorAndDiscardElsewhere` 原来在确认卡片存好之后马上读判定结果，判定结果这时可能还没返回，全量跑时偶发失败。现在改成等三个判定都到了再检查。

## 自测结果

闸门（研发在 `8600211f` 上跑过）：`gofmt -l internal cmd` 无输出，`go vet ./...` 通过，`go test -count=1 ./...` 全部通过，`git diff --check` 无输出，`node --check internal/setup/web/*.js` 通过。

模拟（合成临时目录）：

| 测试 | 覆盖 |
|---|---|
| `internal/policy/ancestor_test.go` `TestDeleteAncestorWildcard` | 默认和五个开关全开各跑一遍。下面这些都命中 `ask.delete-ancestor`：`rm -rf ../*`、`../a*`、`../b*`、`../ap?`、`../[a-z]pp`、`../{app,lib}`、`../*/build`、`cd .. && rm -rf app*`、`cd .. && rm -rf *`、`~/*`、`~/project/*`、`<上级>/*`、`<上级>/ap*`、`/*`、`<指向上级的软链接>/*`、加引号的 `'../*'`、`mv ../* …`、`find ../* -delete`、文件工具删除 `<上级>/*`。下面这些照常直接做：`./*`、`*`、`./build/*`、`build/*.o`、`<工作区>/*`、`../app/*`、`internal/{a,b}`、临时目录、`find . -name *.o -delete`。另一个工作区 `<otherws>/*` 默认是 `ask.delete`，「删除」开关打开后直接做，和原来一样。 |
| `internal/scheduler/loose_test.go` `TestLooseAsksAncestorAndDiscardElsewhere` | 新加 `cd repo && rm -rf ../*`、在上级目录里 `rm -rf rep*` 两条。开关和按文件夹的权限全开时，各发一张确认卡片，规则是 `ask.delete-ancestor`。修完时序问题后单独连跑 5 次都通过。 |
| 第 1 轮的测试 | `TestDeleteAncestor`、`TestDiscardOtherRepo`、`TestAncestorAndDiscardOtherNotSwitchable`、`TestTeamRefusesAncestorAndDiscardElsewhere` 都没改，全部通过。 |

反向检查：把 `beforeWildcard` 的判断关掉再跑 `TestDeleteAncestorWildcard`，有 38 项「应先问」失败（两种配置各 19 项），不该拦的项都通过。

实测：没有用真实 kiro-cli 跑，改动只在判定层和引导页文案，以上都是模拟结果。

## 已知边界

- 通配符按固定目录判断，比实际更严。例如 `rm -rf ../b*` 只删旁边以 b 开头的项目，不删工作区，也会先问。
- 加了引号的 `'../*'` 不会展开（只删名叫 `*` 的文件），也按通配符算，同样会先问。
- 删除路径带变量认不出，直接做（P2，产品已定不修，文档已写明）。
- 第 1 轮列的边界不变：整轮放行见 #73；别的仓库里的 `git rm -f`、`update-ref` 等不扩大范围；只看命令文本。

## 验收的规矩

- 只用临时目录和合成数据：在 `$TMPDIR` 或 `t.TempDir()` 里建工作区、上级文件夹和别的仓库。不碰 `/Users/mingzhong/workspace` 下的真实项目，也不在真实目录上运行 `rm -rf`、`git reset --hard` 这类命令。
- 不改源码，不提交，不推送，不合并。临时测试文件放在仓库外，或者验收完删掉，保持 `git status` 干净。
- 不重启正式服务，不动正在运行的 AgentRelay 及其数据目录。
- 需要看引导页时，用 `agentrelay serve --foreground --dev --data-dir <临时目录>` 起一个临时实例，端口先用 `lsof` 确认没有被占用，看完就停掉。
- 报告的「结论：」这一行只写「通过」「退回」「需要产品决策」中的一个词，补充说明另起一行写。
