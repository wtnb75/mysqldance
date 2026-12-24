# B-296: CockroachDB 向け `--target cockroachdb`

決定と受け入れ条件は `docs/backlog/B-296.md`。

1. 単体テストを先に書く（`cmd/mysqldance` の target 検査、`internal/writer` の接頭辞インデックスとビュー、`internal/source` の check 対象）。
2. `writer.Postgres` に cockroachdb の印を足し、`NewCockroachDB` を用意して接頭辞インデックスとビューの検査だけを変える。
3. `cmd/mysqldance` の `--target` と `--pg-schema` の検査、`internal/checkrun` の C11、`internal/source` の C09/C17 を cockroachdb に対応させる。
4. 統合テストの dump 先を環境変数で切り替え、`task test:integration:cockroach` が `--target cockroachdb` の出力（長い値を持つ接頭辞インデックスと `NULL IN (flag, 1)` のビューを含む）を復元できるようにする。
5. `README.md` の `--target` の説明と「Compatibility」の表、設計書 11 節を合わせる。
