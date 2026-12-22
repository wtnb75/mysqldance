# B-220: PostgreSQL 向けのビューで、列のテーブルを解決してから boolean 列・生成列を判定する

項目: `docs/backlog/B-220.md`。方針: 設計書 21 節（21.4、21.6）。

## 変えるファイル

| ファイル | 内容 |
| --- | --- |
| `internal/writer/postgresview_scope.go`（新規） | `UNION` の枝ごとの「修飾子 → 表名」（`pgBranches`）と、`修飾子.列` の解決（`resolvePGColumns`） |
| `internal/writer/postgresview.go` | `pgViewEnv.Tables`（表ごとの列の boolean / 生成列）、`checkBool` が解決結果を使う、コメントの修正 |
| `internal/writer/sqliteview.go` | `convertView` が `convert` の前に解決する（`viewConv.resolved`） |
| `internal/writer/postgres.go` | `pgCheckContext` が `Tables` の列名も小文字にする |

## 手順

1. 単体テストを先に書く（`internal/writer/postgresview_scope_test.go`）。env は `newPGViewEnv(defs)` で作る。失敗を確かめる。
2. 実装する。
3. 統合テスト（`internal/dump/postgres_view_scope_test.go`、`TestPostgresViewColumnScope`）を足す。
4. 設計書 21 節と `README.md` のビューの説明を直す。
5. `task check`、`task test:integration`、`task test:integration:postgres`、`task test:integration:cockroach`。

## 規則

- 解決するのは、枝の一番外側の `FROM` / `JOIN` の表を指す修飾子（別名、なければ表名）で、その表にその列があるときだけ。
- `(select ...)` の中は解決しない。派生テーブルの別名、`db`.`table`、同じ修飾子の重複は解決しない。`FROM` の形が想定外なら、その枝は何も解決しない。
- 解決できないときは、今のとおり列名だけで判定する（拒否する側に倒す）。
- CHECK 制約の判定、`checkGroupBy`、列同士の比較は変えない。
