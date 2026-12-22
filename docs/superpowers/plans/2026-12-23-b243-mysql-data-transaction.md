# B-243: `--target mysql` のデータファイルをトランザクションで包む

決定と受け入れ基準は `docs/backlog/B-243.md`、測定は設計書 22 節。

## 変更

1. `internal/datafile/stream.go`: `Stream.WrapStatements(begin, end)`。ファイルの最初の `INSERT` の直前と最後の `INSERT` の直後に書く。行の無いファイルには書かない。
2. `internal/writer/mysql.go`: 既定で包む。`WithTransaction(false)` で外す。
3. `internal/dump/dump.go`: `Options.NoTransaction`。`Options.Writer` と併用できない。
4. `cmd/mysqldance/main.go`: `--no-transaction`。`--target mysql` 以外では使い方のエラー。
5. `internal/dumpread/dumpread.go`: `START TRANSACTION;` / `COMMIT;` を読み飛ばす（`INSERT` の途中はエラー）。
6. `README.md`、設計書 22.9。

## テスト

- 単体: ストリーム（複数ファイル、行なし）、ライタ（変更前のバイト列との一致、マーカ行の位置）、フラグ、`dumpread`。
- 統合: 復元、2 回の実行と `--jobs` のバイト一致、`--no-transaction` との差が 2 行だけ。
