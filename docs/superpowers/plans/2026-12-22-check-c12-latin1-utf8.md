# `mysqldance check` の C12（`latin1` の列の UTF-8 の検出）: 実装計画（B-128）

仕様はバックログの B-128（設計書 13.4、14.4）。

## 変更

1. `internal/source/checklatin1.go`（新規）
   - 対象: 基底表の、生成列でない `latin1` の列。
   - 表ごとに 1 回の走査。`CAST(col AS BINARY) <> CAST(CONVERT(col USING ascii) AS BINARY)` の OR で行を絞り、列ごとに Go で ASCII を除いて `utf8.Valid` で数える。
   - キーは `chooseKey` / `keyTypes` / `orderByClause` / `rowName` をダンプと共有する。キーを出さない表（キーなし、キーに `latin1` の列・生成列・読めない列、キー列か対象列に `@mask:`）は件数だけで、`ORDER BY` も付けない。
   - 分類と推奨オプション（`latin1.ParseSpecs` で往復できる名前だけ）は純粋関数にして単体テストする。
2. `internal/source/rows.go`: 値の型付けを `cellValue` に切り出し、キーの読み出しで共有する。
3. `internal/source/checkcatalog.go` / `inspect.go`: `--no-scan` でないときに C12 を呼ぶ。`checkSnapshot` に `version` を渡す。
4. `internal/source/checkzero.go`: `noScanFinding` の文言に C12 を足す（ID は C09 のまま）。
5. `cmd/mysqldance/check.go`: usage。
6. `README.md`、設計書 13.4、14.2 の 5、14.4。

## テスト（先に書く）

- `internal/source/checklatin1_test.go`: 分類、例の 5 件、推奨の条件、キーを出さない条件、問い合わせがガードを通ること。
- `internal/source/inspect_latin1_itest_test.go`: 受け入れ条件の統合テストと、0x80 から 0xFF の全バイト。
