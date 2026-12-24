# B-221: 式・生成列を通して読む UNIQUE の拒否

## 方針

- `internal/mask`: `CatalogColumn.GenExpr`、`CatalogIndex.Expressions` を足す。`uniqueReader` が、生成列を推移的にたどり（訪問済みの集合で循環を避ける）、式のキーか生成列のキーで対象の列を読む UNIQUE インデックスの名前を返す。列を読むかの判定は B-208 の `exprMentionsColumn`。
- `Resolve`: 列全体の規則は `checkKeys` の `BreaksKeys` の後、JSON パスの規則は `BreaksKeys` の leaf があるときに調べる。`checked: true`（`fixed` / `nullify` だけで書ける。パーサは変えない）があれば通す。`nullify` は `BreaksKeys` でないので対象外。エラー文にはインデックス名を出し、式は出さない。
- `internal/source`: `MaskCatalog` だけで式を読む。生成列があるときだけ `COLUMNS.GENERATION_EXPRESSION`、式のキー（列名が NULL）があるときだけ `STATISTICS.EXPRESSION` を読む（5.6 / 5.5 や MariaDB に無い列を問い合わせない）。`unescapeCheckClause` をかける。UNIQUE が読む式が空なら黙って通さずエラー。
- `README.md` のマスクの節を更新する。

## テスト

- 単体: 式の UNIQUE、生成列の UNIQUE（2 段）、複合インデックス、JSON パス、非 UNIQUE、マスクしない列を読む式、文字列リテラル内だけの同名、keep / nullify だけのパス、`checked: true`。
- 統合: 実サーバーのカタログから読んだ式（文字列リテラルの後ろに列がある形を含む）。
