# B-236: `check` の C17（文字集合に割り当てのない符号の検出）

仕様は `docs/backlog/B-236.md`。

## 変更

1. `internal/source/checkunassigned.go`（新規）: 基底表の、生成列でない、`hasUnassignedCodes` が真の列を、表ごとに 1 回の走査で `COALESCE(SUM((rawCheckSelect(c)) IS NOT NULL), 0)` として数える。対象の列がない表には問い合わせを送らない。名前を送れない列は C12 と同じく `unknown` にする。
2. `internal/source/checkzero.go` / `checkcatalog.go`: `InspectOptions.ReplaceUnmappable` を足す。行を読む検査を `rowFindings` にまとめ、`--no-scan` の文言に C17 を足す。
3. `internal/checkrun` / `cmd/mysqldance/check.go`: `--replace-unmappable` を通す。
4. `README.md` の `check` の節と、設計書 13.3 / 13.4 / 13.6 / 13.7。

## テスト

- 単体: 重大度、対象の列のない表と `--no-scan` で問い合わせを送らないこと、フラグ。
- 統合（`internal/source`）: 件数、対象外の列、`SELECT` だけのアカウント、送れない名前。
- 統合（`internal/dump`）: 同じ DB のダンプ（3 つの `--target` と `--replace-unmappable`）との一致。
