# B-246: `check` のロック権限の検査（C03）と `--jobs` / `--no-lock`

## 変更

- `internal/source/grants.go`: `*.*` の権限だけを見る `grantSet.coversGlobal`。
- `internal/source/checklock.go`（新規）: C03。順に、ロックを持たない方言は出さない → ロックが要らなければ権限を読まずに ok → `resolveGrants` で判定（held: ok、なし: error、判定できない: unknown）。
- `internal/source/inspect.go`: DB のループの後に、server の C03 を 1 件出す（非 InnoDB はダンプと同じ `nonInnoDBTables`）。
- `internal/source/checkcatalog.go`: `--no-lock` のとき C06 を warn にする。
- `cmd/mysqldance/check.go`: `-j` / `--jobs` / `--no-lock`。検証の文言は `main.go` と共有する。
- `README.md`、設計書 13.4。

## テスト

- 単体: C03 の全分岐、`coversGlobal`、C06 の warn、使い方のエラー（終了コード 2）。
- 統合: `RELOAD` のあるアカウント、ないアカウント、ロール経由で、C03 が `Open` の成否と一致し、送る文が読み取りだけであること。
