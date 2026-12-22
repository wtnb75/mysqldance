# B-222: 照合順序でだけ一致する外部キーをマスクの前に検出する

仕様は `docs/backlog/B-222.md`。

## 変更するファイル

1. `internal/mask/foldedkeys.go`(新規): `(*Rules).FoldedKeys(cat, reg)`。規則とカタログから、調べる外部キーの一覧を作る純粋な関数。
   - 子の表は行を出力するものだけ。親は `checkKeys` と同じ方法で解決する。DB は名前順。
   - バイト比較する列: 親子の両方に列全体の変換があり(`keep` などの `NoChange`、`hash_uuid`、`hash_ulid` を除く)、照合順序を持つ文字列の列。
   - バイト比較する列に `_bin` / `binary` でない照合順序が 1 つもない外部キーは出さない。
   - `fixed` は親子が同じ出力になり、`nullify` は子が `NULL` になるので、参照は切れない。バイト比較せず、`nullify` を含むキーは出さない。
2. `internal/source/foldedkeys.go`(新規): `(*Snapshot).CheckFoldedKeys(ctx, keys)`。`s.conn` で `COUNT(*)`(`EXISTS` と `NOT EXISTS`)を送る。`--where` は子の条件を外側に足す。該当する外部キーをまとめてエラーにし、値は出さない。一覧が空なら何も送らない。
3. `internal/dump/dump.go`: `resolveMask` の直後に 2 を呼ぶ。
4. `internal/mask/validate.go` の `checkKeys` のコメント、`README.md` の「Domains and foreign keys」と「Failure handling」。

## テスト(先に書く)

- `internal/mask/foldedkeys_test.go`: 対象の選び方。
- `internal/source/foldedkeys_test.go`: 一覧が空なら問い合わせを送らない。問い合わせの形。
- `internal/dump/mask_fk_collation_test.go`(統合): Acceptance の各ケース。
