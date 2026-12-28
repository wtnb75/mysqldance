# B-256: JSON Lines 形式の出力（`--format jsonl`）

決定と受け入れ条件は `docs/backlog/B-256.md`。設計は設計書 16 節（16.4〜16.6）。
CLI は `--format sql|jsonl`（既定 `sql`）。`jsonl` のファイルは
`<db>.00-schema.json` と `<db>.10-data.<table>.jsonl`（分割は `.0001.jsonl`）。

## 値の表し方（`schema.json` の `formats` と列の `format`）

列は `database/sql` の `DatabaseTypeName` で分類する（`sqlvalue.Literal` と同じ分類）。

| `format` | 値 | 列の型 |
| --- | --- | --- |
| `number` | JSON の数値。`-0` は `-0.0` | TINYINT / SMALLINT / MEDIUMINT / INT（UNSIGNED を含む）、YEAR、FLOAT、DOUBLE、REAL |
| `decimal-string` | JSON の文字列（10 進の数字） | BIGINT（符号の有無を問わない）、DECIMAL、NUMERIC、BIT（幅は列の `type`） |
| `hex-string` | JSON の文字列（大文字 16 進、接頭辞なし） | BINARY、VARBINARY、BLOB 系、GEOMETRY、VECTOR |
| `date-time` | JSON の文字列（MySQL のテキスト表記） | DATE、DATETIME、TIMESTAMP、TIME |
| `string` | JSON の文字列（UTF-8） | そのほか（CHAR、VARCHAR、TEXT、ENUM、SET、JSON など） |

- `NULL` は `null`、空文字は `""`。
- 不正な UTF-8 の文字列、および元のバイト列を持つ値（`sqlvalue.Value.Original` / `LostOriginal`）は、
  値を出さないエラーにする（`table "db.t", column "c": ...`）。
- 非 ASCII は UTF-8 のまま（`\uXXXX` にしない）。`"`、`\`、制御文字だけ JSON のエスケープ。

`schema.json` は、`database`、`format`（`mysqldance-jsonl-1`）、`formats`（上の表の説明）、
`null`、`text`（UTF-8 のまま）、`tables`（表名順、列は列順）を持つ。列は
`name`、`type`（`source.ColumnDef.Type`、MySQL の型の文字列）、`nullable`、`charset`、`format`。
生成列は出力せず、警告する（ほかの writer と同じ）。ビューは出力せず、1 つずつ警告する。
索引・外部キー・CHECK 制約は `schema.json` に含めず、README にそう書く。
`--latin1-as` で utf8mb4 にした列は、`charset` が `utf8mb4` になる（`dump.utf8Defs` のとおり）。

## タスク

1. **`internal/naming`**: `PlanOptions.JSONL bool` を足す。`jsonl` の `Plan` は
   `SchemaFile()` が `<db>.00-schema.json`、`DataFileParts()` が `<db>.10-data.<table>[.NNNN].jsonl`。
   `IsOwned` は形式によらず両方の名前を持つ（形式を切り替えたときに古いファイルが消える）。
   `ParseFile` に `KindSchemaJSON`（`.00-schema.json`）と `KindDataJSONL`（`.10-data.*.jsonl`）を足す。
   長い名前の短縮は `.json` / `.jsonl` の長さで数える。テスト先行。
2. **`internal/datafile`**: `KeyHash(row []string, keyCols []int) uint32` を公開する（`keyHash` の別名）。
   JSONL の writer は SQL と同じ行文字列（`sqlvalue.Literals`）で同じハッシュを計算し、同じ位置で
   ファイルを切る。
3. **`internal/writer`**: `JSONL` writer を足す。`Writer`、`JSONLWriter`（マーカー interface
   `JSONL()`）を実装する。`NeedsDefs()` は true。`WriteSchema` は `schema.json` を書く。
   `NewRowWriter` は 1 行 1 JSON オブジェクト（キーは列順、空白なし）を `\n` で書く。
   `--rows-per-file` は `datafile.KeyHash(sqlvalue.Literals(row), keyColumns(t)) % RowsPerFile`
   が 0 の行の後で次の行から新しいファイルにする。空の表も 1 ファイル（0 バイト）。
   エラーは表と列を名乗り、値を含めない。`Marked` は実装しない（マスクは未対応）。
4. **`internal/dump`**: `planFiles` は writer が `writer.JSONLWriter` なら `PlanOptions.JSONL`
   を立てる。`Run` は JSON Lines writer と `Gzip`・`Archive`・`Summary`・マスク指定の併用を断る。
   `@mask:` タグがあるときも断る（出力ディレクトリを触る前）。`units.go` の `unitRank` に新しい
   `Kind` を足す。
5. **`internal/dumpread`**: `Open` は `KindSchemaJSON` / `KindDataJSONL` のファイルがあれば、
   JSON Lines のダンプは読めないというエラーにする（黙って空にしない）。`scan` と `scan-k` の両方が
   このパッケージを使う。
6. **`cmd/mysqldance`**: `--format sql|jsonl`（既定 `sql`）を足す。`jsonl` では
   `writer.NewJSONL(data)` を `opt.Writer` に入れる。使い方のエラー: `--target` を明示、
   `--compress gzip`、`--archive tar`、`--summary`、`--mask-rules`、`--salt-file`、
   `--mask-context`、`--rows-per-insert` を明示、`--max-insert-bytes` を明示、
   `--no-transaction`、`--replace-unmappable`。`--rows-per-file` と `--git-commit` は使える。
   `--definer`・`--sql-security` は他の非 MySQL target と同じく効かない（usage にそう書く）。
   `--latin1-as` は使える。ヘルプの usage を更新する。
7. **`README.md`** と設計書 16 節: 「JSON Lines output」節、`--format` の行、関係するフラグの行、
   「Re-dumping and removing stale files」、「Failure handling」、「Splitting large tables」、
   「Limitations」、16.9 実装（B-256）と後続項目。
8. **後続項目**: JSON Lines とマスク、`--compress gzip` / `--archive tar`、`--summary`、
   `schema.json` の列以外（索引・外部キー・CHECK・ビュー）を `deskil solo new` で積む
   （`depends = ["B-256"]`）。
9. **検証**: `task check`、`task test:integration`、`task test:integration:postgres` は不要
   （PostgreSQL 向けの writer は変えない）。
