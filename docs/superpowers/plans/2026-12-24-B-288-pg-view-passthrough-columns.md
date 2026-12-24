# B-288: PostgreSQL 向けのビューが素通しする非 boolean 列の検査

決定と受け入れ条件は `docs/backlog/B-288.md`。

1. 単体テスト（`internal/writer/postgresview_viewpass_test.go`）を先に書く。
2. `pgViewEnv.addView`（`postgresview_viewcols.go`）で、非 boolean の素通し列も登録する。数のリテラルと区別するため、`pgOperand` に列かどうかの印を足す。
3. 理由の文で、ビューの列はビュー名を示す（`postgresview.go`、`postgresview_mixed.go`、`postgresview_condition.go`）。
4. 統合テスト（`internal/dump/postgres_view_passthrough_test.go`）で、拒否する形を PostgreSQL が拒否し、出力する形が復元できることを確かめる。
5. 設計書 21.6 と `README.md` を合わせる。
