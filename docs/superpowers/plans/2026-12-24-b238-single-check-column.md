# B-238: 割り当てのない符号の判定列を 1 列にする

項目: `docs/backlog/B-238.md`。出力は変えない。

## 変更

対象の列ごとの 2 列（`lossCheckSelect`、`rawCheckSelect`）を 1 列 `lostCheckSelect` にする。

```sql
CASE WHEN v IS NULL OR <往復の比較> THEN NULL ELSE COALESCE(HEX(CAST(v AS BINARY)), '-') END
```

`NULL` は「往復できる（または値が NULL）」、16 進は原文、`-` は「往復できないが `HEX` が作れない」（B-278）。

1. テストを先に直す: `internal/source/charset_test.go`、`rawbytes_test.go`（往復の比較が列ごとに 1 回だけ、を含む）、`checkunassigned_test.go`
2. `internal/source/charset.go`、`rows.go`（`cellLayout`、`cellValue`、`selectList`）、`checkunassigned.go`（同じ式から 2 つの件数）
3. 変更前・変更後・判定なしの 3 つの実行ファイルで、`cp932` 4,000,000 行のダンプ時間を各 3 回測る。**変更後の平均が変更前より短くなければ、コードを戻して結果だけを書く**
4. 設計書 11 節と C17、`docs/review-decisions.md` の関数名
5. `task check` と統合テスト（`test:integration`、`mariadb`、`mysql57`、`mysql56`、`mysql55`、`mysql9`）
