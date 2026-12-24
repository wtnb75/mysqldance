# B-278: `HEX` が `max_allowed_packet` を超える値を黙って `?` にしない

原因: `rawCheckSelect` は「往復できる」を `NULL` で表すため、`HEX` がサーバーの `max_allowed_packet` を超えて `NULL` になった値（MariaDB）と区別できない。

## 方針

- `internal/source`: 判定の列（`lossSelect`。往復できないは 1、それ以外は 0）を `HEX` の列の前に足す。`C17` は判定の列で数える。行の読み出し（`selectList`、`cellLayout`、`ScanRows`、`latin1` の走査）は、対象の列ごとに 2 項目を読む。
- `internal/sqlvalue`: 「往復できないが元のバイト列が無い」状態を `Value` に持たせる。エラーにするかはライタが決める（マスクが作り直した値は今まで通り対象外）。
- `internal/source/rowcodec.go`: その状態をソートの往復とソートキーに保つ。
- `internal/writer`: MySQL 向けは表と列を示すエラー。SQLite・PostgreSQL 向けは今の往復できない値と同じ（`--replace-unmappable` なしはエラー、ありは `?` と件数）。
- `README.md`: Value formats、Failure handling、`C17` の節を更新する。

## テスト

読み出し、ソートの往復、各ライタの単体テストと、MariaDB の統合テスト（`@@max_allowed_packet` の約 60% の値で、ダンプの失敗と `C17` の 1 件。往復できる大きい値は成功する）。
