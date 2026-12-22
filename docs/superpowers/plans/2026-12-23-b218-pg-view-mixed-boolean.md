# B-218: PostgreSQL 向けのビューの、boolean 列と整数列の混在

設計書 21.4 の表に従う。型は推論しない。列は B-220 の部品（`resolvePGColumns`）で解決する。

## 対象と判定

`CASE`（`IF()` を含む）の枝、`UNION` の同じ位置、比較の両辺を、次の 4 種類に分ける。

| オペランド | 種類 |
| --- | --- |
| 解決できた boolean 列 | bool |
| 数のリテラル（符号・括弧つきを含む）、解決できた boolean でない列 | 数 |
| `NULL`、`TRUE`、`FALSE` | どれとも合う |
| その他（式、関数、解決できない列） | 不明 |

- bool と数: 理由つきの警告にして出力しない。
- bool と不明: 出力して、専用の警告（PostgreSQL が拒否しうる）を出す。
- 解決できた bool 列がない: 何もしない（ビュー経由の列は B-280）。

## 手順

1. 単体テスト `internal/writer/postgresview_mixed_test.go`（失敗を確認する）。
2. `internal/writer/postgresview_mixed.go` に検査を書き、`convertView`（`sqliteview.go`）から `convert` の成功後に呼ぶ。警告は `writeViews` で別の文にする。
3. 統合テスト `internal/dump/postgres_view_mixed_test.go`（拒否する形は、生のビューを PostgreSQL が拒否することも確かめる）。
4. 設計書 21 節と `README.md` を合わせる。
