# B-286: `check` が `--case-safe-names` を受け付ける

`docs/backlog/B-286.md` の決定どおり、`mysqldance check` にダンプと同じ `--case-safe-names` を足し、C10 の衝突をダンプと同じファイル名で判定する。

## 変更

1. テスト(先に書く): `internal/source/checkstructure_test.go`(表とデータベースの大文字小文字違い)、`cmd/mysqldance/check_test.go`(フラグとヘルプ)、`internal/checkrun`(`inspectOptions()` への受け渡し)、`internal/source/inspect_structure_itest_test.go`(実サーバー)
2. `cmd/mysqldance/check.go`: フラグ、ヘルプ
3. `internal/checkrun/checkrun.go`: `Options.CaseSafeNames`
4. `internal/source/checkzero.go`: `InspectOptions.CaseSafeNames`
5. `internal/source/inspect.go`、`internal/source/checkstructure.go`: `naming.PlanOptions{CaseSafe: true}` で判定。フラグ付きで残る衝突には `--case-safe-names` を推奨しない
6. `README.md` の C10 の行とフラグの一覧、設計書 13 節

フラグなしの C10 の文面と推奨、`lower_case_table_names` が 1/2 のときの info は変えない。
