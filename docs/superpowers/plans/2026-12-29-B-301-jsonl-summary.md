# B-301: JSON Lines 出力に `--summary` を足す

決定と受け入れ条件は `docs/backlog/B-301.md`。B-256 で保留した `--summary` の併用を実装する。

## 方針

- `--format jsonl` で `--summary` と `--summary-format` を使えるようにする。`--archive tar` との併用は SQL と同じく拒否したまま。
- 単位は `<db>.00-schema.json`（`KindSchemaJSON`）と、表ごとの `<db>.10-data.<table>[.NNNN].jsonl` を 1 つにまとめたもの（`KindDataJSONL`）。`naming.ParseFile` と `groupUnits` の既存の分け方に乗る。
- 比較は data の表（`KindData`・`KindDataJSONL`）が行数、それ以外は行数ではなく `summary.Lines`。`KindDataJSONL` は `summary.Lines`（1 行 = 1 レコード）で数える。`KindData` だけ `summary.Rows`（`(` で始まる行）を使う。
- `sql` と `jsonl` を切り替えた回は、単位の種類が違うので前の形式が `removed`、新しい形式が `added` になる。
- `--summary` の有無で出力ファイルはバイト単位で同じ（既存の仕組みどおり、比較は読み取りだけ）。

## タスク

1. **`cmd/mysqldance`**:
   - `--format jsonl` と `--summary` の併用を拒否する usage チェックを外す。
   - `--format` のヘルプから `--summary` をエラーの列挙から外し、`--summary` と `--summary-format` が使えることを書く。
   - `summary.go` の `unitOf` で `KindDataJSONL` も `rows` を返す。
   - `jsonl_test.go` の「summary は usage error」テストを、`--format jsonl --summary`・`--summary-format` が通ることのテストに変える。
2. **`internal/dump`**:
   - `Run` の JSON Lines writer と `Summary` の拒否を外す。
   - `summary_test.go`（unit）に JSONL 用のテストを足す:
     - `KindSchemaJSON` は行、`KindDataJSONL` は 1 行 = 1 レコードで数える。
     - `--rows-per-file` の分割ファイルが表ごとに 1 単位（`KindDataJSONL`）になる。
     - `sql` と `jsonl` の切り替えで前の形式が `removed`、新しい形式が `added` になる。
     - JSONL の行の追加・削除・変更の数が同じ変更を SQL で出力したときと一致する。
     - `--compress gzip` の JSONL ファイルも非圧縮と同じ単位・件数になる（unit、`compress_test.go` か `summary_test.go`）。
   - 実行テスト（統合）: `Run` を JSONL writer と `Summary` で 2 回実行し、件数と、`--summary` の有無で出力ファイルがバイト単位で同じことを確かめる。
   - `jsonl_test.go` の「Summary を拒否する」テストを削除する。
3. **`README.md`**:
   - `--format` の説明から `--summary` がエラーという記述を外す。
   - `--summary` の行から「`--format jsonl` と併用不可」を外し、JSON Lines での単位と件数の数え方を書く。
   - 「JSON Lines output」節に `--summary` の段落を足し、`--summary` が未対応という記述を消す。
   - Limitations の `--summary` 未対応の記述を消す。
4. **検証**: `task check` と `task test:integration`。
