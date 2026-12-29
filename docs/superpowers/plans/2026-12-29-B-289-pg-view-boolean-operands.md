# B-289: PostgreSQL 向けのビューで boolean の被演算子を出力する

決定と受け入れ条件は `docs/backlog/B-289.md`。

1. 単体テスト（`internal/writer/postgresview_booloperands_test.go`、既存の `postgresview_viewcols_test.go` の更新）を先に書く。
2. `checkBool`（`postgresview.go`）で、ビューの解決できた boolean 列の `IN` / `BETWEEN` と `COALESCE` / `IFNULL` / `NULLIF` の一律拒否をやめる（CHECK 制約と未解決の列名は今のまま拒否する）。
3. `pgMixed`（`postgresview_mixed.go`）に `env` を持たせ、`COALESCE` / `IFNULL` / `NULLIF` の呼び出しを「引数がすべて `TRUE` / `FALSE` / `NULL` か解決できた boolean 列のときに boolean を返す式」として扱う。boolean の左辺の `IN` / `BETWEEN` は、他の被演算子がすべて boolean と分かるときだけ許し、副問合せは 1 列の boolean 列だけを選ぶもの（UNION・式なし）だけ許す。混在・型の分からない引数と、boolean の式を数として使う形を拒否する。
4. ビューの出力列（`postgresview_viewcols.go`）と派生テーブルの boolean 出力列（`postgresview_scope.go`）を boolean として引き継ぐ。
5. 統合テスト（`internal/dump/postgres_view_boolean_operands_test.go`）で、出力する形が PostgreSQL に復元でき、拒否する形を生のビューが拒否されることを確かめる。
6. 設計書 21.5 / 21.6 と `README.md` を実装に合わせる。
