# B-249: `check` の C11（`--target` に入らない値）

決定と受け入れ基準は `docs/backlog/B-249.md`。

## 方式

- `writer` は `source` を import するので、C11 は `internal/checkrun` に置き、`InspectWith` の後に `--target sqlite` / `postgres` だけで走らせる。`--target mysql` は何も送らない。
- データベースごとに、既定のデータベースを接続に指定した読み取り専用のセッションを開く（`source.OpenCheckSnapshot`）。ダンプの `USE` と同じく、`SHOW CREATE VIEW` が自分のデータベースを修飾しない。
- 値: `writer.ValueChecker`（PostgreSQL のライタだけが実装）。`NewRowWriter` と同じ列ごとの変換を呼ぶ。行は並べ替えずに読む（`Snapshot.ScanRows`）。
- ゼロ日付（年 0、月 0、日 0）は C09 だけ。それ以外の拒否される日付は C11。値はメッセージに出さない（`sqlvalue.ValueError.Reason`）。
- 構造: ライタの `WriteSchema` / `WriteConstraints` を `io.Discard` に向け、警告を `warn`、エラーを `error` にする。トリガー・ルーチン・イベントの警告は `writer.Omitted*` に移してダンプと共有する。
- 読めないもの（権限、`check` が送らない名前）は `unknown`。接続とコンテキストのエラーは中断する。

## タスク（テストを先に書く）

1. `sqlvalue`: `ValueError`（`Error()` は今の文言のまま）
2. `writer`: `ValueChecker`、`OmittedTriggers` / `OmittedRoutines` / `OmittedEvents`（`dump` も使う）
3. `source`: `ScanRows`、`OpenCheckSnapshot`、`InspectOptions.Sent`、`--no-scan` の info の文言
4. `checkrun`: C11（単体テストは偽の読み取り元）
5. 統合テスト: `internal/dump` で、ダンプの成否と error の有無の一致、読み取りの文だけ
6. `README.md`、`check --help`
