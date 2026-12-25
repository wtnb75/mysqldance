# B-263: `--compress gzip` と `--summary` を同時に使い、圧縮方式の切り替え直後も表ごとに比べる

概要: B-160 は `--compress gzip` と `--summary` の同時指定を使い方のエラーにした。また、gzip の出力の後に `--compress none --summary` で実行すると、前回の `*.sql.gz` は `unparsed` として読まずに報告し、新しいファイルは追加になる。展開して表ごとに比べられるようにする。

## 方針

- `internal/dump/units.go`: `groupUnits` はファイル名の `.gz` を外して `naming.ParseFile` に渡し、gzip のファイルと非圧縮のファイルを同じ表の単位にまとめる。外したあとに解析できない名前は今までどおり `unparsed` にする。
- `internal/dump/summary.go`: 読み取りは `internal/dumpread` の gzip の扱いに合わせ、`.gz` は `gzip.NewReader` で展開して読む（速い道の `sameFile` も展開したバイト列で比べる）。展開できない `.gz` は比較を失敗させず、`unparsed`（`Unread`、`Exact` は false）として報告する。前回の `.gz` を読まない特別扱い（`Unread`）はなくす。切り替え直後も前回のファイルと今回のファイルが同じ単位になり、展開した内容で件数を比べる。
- `internal/naming/parse.go`: `.gz` を外すのは呼び出し側だというコメントに直す。
- `cmd/mysqldance/main.go` と `internal/dump/dump.go`: `--compress gzip` と `--summary` の併用を拒否する検査を外す。アーカイブとの併用の拒否はそのまま。
- `README.md`: フラグ表と「Compressed output」節を、`--summary` が `.gz` を展開して比べ、展開できない `.gz` は `unparsed` で件数が不正確だと書く形に直す。`--summary` の行の `unread` の説明も合わせる。
- 設計書 15 節と 19.9: 圧縮ファイルの読み方、切り替え直後、展開できない `.gz` の扱いを書き、実装に合わせる。

## テスト

- `internal/dump/summary_test.go`: 前回と今回が両方 gzip のとき、`--compress gzip --summary` の件数が非圧縮の場合と一致する。`none` から `gzip`、`gzip` から `none` に切り替えた直後も同じ件数になる。展開できない `.gz` はダンプの比較を失敗させず `unparsed`（`Exact` は false、`Unread`）として報告する。速い道も展開したバイト列で比べる。
- `cmd/mysqldance/compress_test.go`: `--compress gzip --summary` が使い方のエラーにならない。
- `internal/dump/compress_test.go`: `Options.Gzip` と `Options.Summary` の併用が拒否されない。
- `task check` と `task test:integration` を通す。
