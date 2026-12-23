# B-280: PostgreSQL 向けのビューの、別のビューを通して読む boolean 列

設計書 21.4 と 21.6 に従う。型は推論しない。

## 方針

- `pgViewEnv` に `Views`（ビュー → 出力列 → 属性）を足す。**boolean 列をそのまま出す出力列だけ**を登録する。式の列は登録せず、今のまま扱う（解決できない列と同じ）。
- `UNION` は、同じ位置のどれかの枝が boolean 列なら boolean（列名は最初の枝）。
- `resolvePGColumns` は、表になければ `Views` を引く。`checkBool` と `checkPGMixed` は変えない。
- 登録は、ビューを出力すると決めた後だけ行う。ビューは依存の順に変換するので、読む側より先に登録される。
- ビューの列名は `BoolCols` に足さない（同じ名前の式の列を拒否してしまうため）。派生テーブル・サブクエリの中のビューの列は見ない。

## 手順

1. 単体テスト `internal/writer/postgresview_viewcols_test.go`（`writeViews` に依存関係つきで通す。失敗を確認する）。
2. `postgresview.go`（`Views`）、`postgresview_scope.go`（解決と出力列の登録）、`postgresview_mixed.go`（`SELECT` 句の分割を共通化）、`sqliteview.go`（登録の呼び出し）。
3. 統合テスト `internal/dump/postgres_view_through_view_test.go`。
4. 設計書 21 節と `README.md` を合わせる。
