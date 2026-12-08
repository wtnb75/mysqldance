# Backlog: done items

`BACKLOG.md` の `# Done` 節にある項目の本文（概要、仕様、受け入れ条件）。`BACKLOG.md` には見出しの 1 行だけを残し、本文はここに置く。完了のときに `impl-backlog` が、ID の昇順の位置に入れる。

普段は読まない。完了した項目の仕様や前提を確かめるときに、`rg -n -A 12 '^## B-NNN ' docs/backlog-done.md` で 1 項目だけ読む。

## B-003 [done|P2] 複数 DB を 1 つのスナップショットで読む
- 概要: 現状は DB ごとに別の接続・別のスナップショットで読むため、DB をまたぐ外部キーやビューの整合性は保証されない。複数 DB を 1 接続・1 トランザクションで読む形にする（設計書 12 節）。
- 前提: 接続は 1 本・トランザクションは 1 つ。DB の切り替えは `USE` で行い、DB ごとのキャッシュ（列カタログ、警告）は切り替えで捨てる。1 DB のときの出力と挙動は変えない。フラグの追加はしない。DDL（スキーマ変更）はトランザクションの対象外で、`information_schema` や `SHOW CREATE` は MVCC されない（従来どおり）。
- 受け入れ条件:
  - [x] 複数 DB の指定時、全 DB が同一時点の内容になる（最初の DB の読み出し後に別の DB を更新しても、後続の DB のダンプに現れない）
  - [x] README の「Limitations」から該当項目を削除する

## B-004 [done|P2] 出力をアトミックにする
- 概要: 一時的な名前で書いてからリネームし、ダンプが途中で失敗しても出力先に不完全な DB が残らないようにする（設計書 12 節）。
- 前提（仕様確定）:
  - 単位は 1 回の実行（全 DB）。全ての DB の全ファイルを出力先内の一時ファイル `.mysqldance-NNNN.tmp`（`.sql` ではないので initdb が読まない）に書き切ってから、まとめて確定する。
  - 確定は「リネームで置き換え → 今回の出力に無い古い所有ファイルを削除」の順。読み出し・書き込み・Ctrl-C の失敗は確定の前に起きるので、前回のダンプには触れない。
  - 確定中の失敗と SIGKILL・電源断は、ファイルシステムに複数ファイルのアトミックな更新がないため範囲外（README に書く）。異常終了で残った一時ファイルは次回の実行の最初に掃除する。
  - 所有ファイルが通常ファイルでない（symlink など）場合は、従来どおり何も書く前にエラーにする（確定の直前にも再検査する）。
  - 一時ファイルは rename の前に fsync する。同じ出力先への並行実行は対象外。
- 受け入れ条件:
  - [x] 書き込み中の失敗・Ctrl-C のあとも、出力先に前回のダンプが完全な形で残る
  - [x] 失敗しても一時ファイルが残らない。異常終了で残った一時ファイルは次回の実行で掃除される
  - [x] 複数 DB の途中で失敗しても、先に処理した DB の前回の出力が変わらない
  - [x] README の「Failure handling」を新しい挙動に合わせて更新する

## B-005 [done|P2] 非トランザクションテーブル（MyISAM など）の一貫性を確保する
- 概要: MVP は警告して続行する。`FLUSH TABLES WITH READ LOCK`（FTWRL）で取得する（`LOCK TABLES` は InnoDB のスナップショットのトランザクションを暗黙にコミットするため使わない）。対象の DB に非 InnoDB の基本テーブルがあるときだけ、FTWRL → `START TRANSACTION WITH CONSISTENT SNAPSHOT` の順に開始し、ダンプが終わる（`Close`）までロックを保持する。非 InnoDB が無ければ従来どおりロックしない。古いバージョンのデータを持ってくる話と合わせて扱う（設計書 12 節）。
- 確定した仕様:
  - 既定: 非 InnoDB があるとき自動でロックする。`--no-lock` を付けるとロックせず、従来の「警告して続行」に戻る。
  - ロックを取れない（RELOAD 権限が無いなど）ときはエラーで終了する。メッセージに `--no-lock` での回避を書く。
  - ロックを取らずに始めたのに、後で非 InnoDB のテーブルが現れたとき（ダンプ中の `CREATE TABLE`）もエラーにする（黙って非一貫にしない）。
  - 非 InnoDB の警告は、ロックを取ったときは出さない（一貫しているため）。`--no-lock` のときは従来どおり出す。
- 受け入れ条件:
  - [x] MyISAM を含む DB のダンプで、ロックを使って一貫した内容を取得できる（ダンプ中、他の接続の MyISAM への書き込みが待たされる）
  - [x] InnoDB だけの DB ではロックを取らない（他の接続の書き込みが待たされない）
  - [x] `--no-lock` でロックを取らず、非 InnoDB の警告が出る
  - [x] RELOAD 権限が無いときはエラーになり、`--no-lock` を案内する
  - [x] ロックによる影響（書き込みの待たせ方、必要な権限、`--no-lock`）を README に書く

## B-009 [done|P2] 巨大テーブルを主キー範囲で分割して出力する
- 概要: ファイル名の末尾に番号を足す（`mydb.10-data.orders.0001.sql`）。辞書順にロードして正しく復元できること（設計書 4.1 節・12 節）。
- 確定した仕様:
  - フラグ `--rows-per-file N`（1 ファイルあたりの平均行数）。既定 0 = 分割しない（既存の出力は変わらない）。
  - 境界は内容で決める。主キー（なければ並べ替えに使う一意キー）の列の値の FNV-1a 32 ビットハッシュ（混ぜたもの）を N で割った余りが 0 の行の後でファイルを閉じる。キーが更新されない限り、1 行の更新で境界は動かない。キーのないテーブルは行の文字列のハッシュを使う。
  - ファイル名: 分割した結果が 2 ファイル以上のときだけ `<db>.10-data.<table>.0001.sql` のように番号を付ける。1 ファイルのときは `<db>.10-data.<table>.sql`（従来どおり）。番号は 4 桁以上のゼロ詰めで、ファイル数の桁数が 4 を超えるときは全ファイルを同じ桁数にそろえる（辞書順を保つため）。
  - 各ファイルは固定ヘッダーを持つ（単独でも流せる）。ファイルの終わりでは `INSERT` 文も閉じる。
- 受け入れ条件:
  - [x] 分割後のファイルを辞書順にロードして、元と同じデータに復元できる
  - [x] 1 行を更新したときの差分が該当する 1 行だけである

## B-012 [done|P1] TLS で MySQL に接続できるようにする
- 概要: `source.Open` は `mysql.NewConfig()` に TLS を設定しておらず、フラグもない（コードを読んだ範囲。`rg -i 'tls|ssl'` でヒットなし）。リモートの MySQL に TCP で繋ぐと、パスワード認証の交換と全行のデータが平文で流れる可能性がある。個人情報を含みうるダンプなので優先度を上げる。着手時に、現状の接続が平文であることをパケットまたはサーバー側の `Ssl_cipher` で確かめる。
- 受け入れ条件:
  - [x] `--ssl-mode`（`disabled` / `preferred` / `required` / `verify-ca` / `verify-identity`。既定は `preferred`）と `--ssl-ca FILE` を追加する。`preferred` はサーバーが TLS 対応なら暗号化し、非対応なら平文にフォールバックする（証明書は検証しない）。`required` は検証しないが、`--ssl-ca` を指定したときは CA で検証する。`verify-ca` は CA チェーンを検証する（`--ssl-ca` 必須）。`verify-identity` はチェーンとホスト名を検証する（`--ssl-ca` 省略時はシステムの CA。`--socket` とは併用不可）。Unix ソケットで `preferred` のときは TLS を使わない。クライアント証明書は対象外
  - [x] TLS を必須にした場合（`required` 以上）、TLS 非対応のサーバーへは接続せずエラーにする
  - [x] 統合テストで、TLS 接続時に `Ssl_cipher` が空でないこと、`disabled` では空であることを確認する
  - [x] README の使い方に追記する（既定が `preferred` になったことを含む）

## B-013 [done|P2] 出力ファイルのパーミッションを指定できるようにする
- 概要: 出力ファイルは `0o666`（umask 適用）、ディレクトリは `0o755` で作られ、既定では同じホストの他ユーザーが読める。README に注意は書いてあるが、ツール側に絞る手段がない。ただし絞りすぎると `docker-entrypoint-initdb.d` として使うとき、コンテナ内の `mysql` ユーザーが読めなくなる。
- 確定した仕様:
  - フラグ `--file-mode MODE` と `--dir-mode MODE`（8 進数。`0640`・`750` など）。指定したときは umask に関係なくそのモードにする。
  - 既定は現状維持（ファイルは `0666`、ディレクトリは `0755`、どちらも umask 適用）。`docker-entrypoint-initdb.d` で読めなくなるのを避けるため。README に書く。
  - `--dir-mode` は、この実行が作った出力ディレクトリだけに効く。既存のディレクトリと、一緒に作る親ディレクトリのモードは変えない。
  - 検証: 9 ビットの権限だけを受け付ける。ファイルは所有者が読めること（`0400` 以上）、ディレクトリは所有者が `rwx` を持つことを要求する。
- 受け入れ条件:
  - [x] ファイルとディレクトリのモードを指定するフラグを追加する（既定は現状維持か絞るかを決めて README に書く）
  - [x] 既存の出力ディレクトリのモードは変えない

## B-014 [done|P2] SIGTERM を処理し、終了時のクリーンアップを確実にする
- 概要: `signal.NotifyContext` は `os.Interrupt` だけを受ける。`docker stop` や `kill` が送る SIGTERM では、書き込み中のファイルが途中で切れたまま残り、トランザクションもサーバー側のタイムアウトまで残る。また `Snapshot.Close` の `ROLLBACK` は `context.Background()` で実行するため、接続が切れていると待ち続ける可能性がある。B-004 のアトミック化とは別に、プロセス終了時の振る舞いとして直す。
- 確定した仕様:
  - SIGINT と SIGTERM を同じ経路（`signal.NotifyContext`）で受ける。
  - `Close` の `ROLLBACK` は 5 秒で打ち切る。超えても接続を閉じるので、サーバー側のトランザクションはそこで終わる。
- 受け入れ条件:
  - [x] SIGTERM でも Ctrl-C と同じ経路で中断し、書き込み中のファイルを削除して終了コード 1 で終わる
  - [x] `Close` の `ROLLBACK` にタイムアウトを設ける

## B-015 [done|P3] 接続と読み取りのタイムアウトを設定できるようにする
- 概要: `mysql.Config` に `Timeout` / `ReadTimeout` を設定していないため、サーバーが応答しなくなるとダンプが待ち続ける。`--connect-timeout`（既定 30s）と `--read-timeout`（既定 0 = 無制限）を追加し、`source.Config` 経由で `mysql.Config.Timeout` / `ReadTimeout` に渡す。`WriteTimeout` は追加しない（クライアントが送るのは短い SQL 文だけで、詰まりは読み取り側で検出できる）。
- 前提: `ReadTimeout` は「応答を 1 回待つ時間」の上限で、行が届き始める前の長いクエリ（巨大テーブルの `ORDER BY`、`FLUSH TABLES WITH READ LOCK` の待ち）も対象になる。既定を 0 にするのはこのため。負の値はエラー。`--read-timeout` を `--lock-timeout` より短くすると、ロック待ちが先に打ち切られるので、README に書く。
- 受け入れ条件:
  - [x] `--connect-timeout`（既定 30s、0 = 無制限）を追加し、到達できないホスト、およびTCP接続は受けるが挨拶を返さないサーバーへの接続が指定時間で失敗する（最初の接続の確立全体に効く）
  - [x] `--read-timeout`（既定 0 = 無制限）を追加し、応答しないサーバーへの問い合わせが指定時間で失敗する。既定では巨大テーブルの正常な読み出しを打ち切らない
  - [x] 負の値はフラグ解析と `source.Open` の両方でエラーになる
  - [x] `README.md` のフラグ表と、`--lock-timeout` との関係を更新する

## B-016 [done|P2] FLOAT / DOUBLE のラウンドトリップ精度を検証する
- 概要: `sqlvalue.Literal` は `FLOAT` / `DOUBLE` をテキストプロトコルの文字列のまま出す。サーバーがこの文字列を何桁で出すかによっては、復元後に値が変わる可能性がある（未確認。設計書 5 節の「浮動小数点の表記」にも検証の記載がある）。この項目は検証だけを行う。不一致が見つかったら、修正は別の項目として積む。
- 結果: `DOUBLE` は `-0` を除いて一致、`FLOAT` は不一致（有効数字 6 桁で出るため）、`-0` は両方で符号が落ちる。修正は B-059。
- 受け入れ条件:
  - [x] 8.0 と 8.4 の実機で、ダンプ → 復元 → 元の値とビット単位で一致するかをテストする（`0.1`、`1e38`、`3.4028235e38`、`1.7976931348623157e308` などを含む）
  - [x] 結果（一致か、不一致ならその値）を設計書の 11 節に書く
  - [x] 不一致があれば、修正を新しい項目として `BACKLOG.md` に追加する

## B-017 [done|P3] 行の整形とハッシュの割り当てを減らす
- 概要: 行ごとに `strings.Join` を 2 回する（キーなしテーブルのソート用に `source.Rows` で 1 回、`datafile.Write` で 1 回）。`datafile.Write` は行ごとに `fnv.New32a()` と `[]byte(text)` を割り当て、`text + sep` も連結して新しい文字列を作る。B-044 のストリーム化で `Rows` の形が変わるなら、そちらに合わせて一緒に直す。
- 前提: `source.Rows` のキーなしテーブルのソート用の `strings.Join` は、B-045 がメモリ内ソートごと置き換えるので触らない（レビュー台帳 R-045）。この項目は `datafile` の行ごとの割り当てを対象にする。
- 結果: `fileStream.add` が行を 1 フィールドずつ書きながら FNV-1a を更新するようにし、`strings.Join`・`fnv.New32a()`・`[]byte` の割り当てをなくした。`keyHash` も同じ関数 `fnvAdd` を使う。ハッシュの対象のバイト列は変わらないので、出力もバイト単位で同じ（`legacy*` との比較テストが通る）。10 万行（5 列）、`go test ./internal/datafile -bench . -benchtime 20x〜40x -count 3〜5`（中央付近の値）、linux/arm64。「前」は `origin/main`（3346727）に `bench_test.go` だけを足して測った（旧実装は残していない）:

  | ベンチマーク | 前 | 後 |
  |---|---|---|
  | `WriteStatements` | 14.9 ms、12.8 MB、200,010 allocs | 8.4 ms、4.6 KB、10 allocs |
  | `StreamSplit`（キーあり、1 万行ごとに分割） | 15.1 ms、12.8 MB、200,054 allocs | 8.9 ms、51.6 KB、53 allocs |
  | `StreamSplitNoKey`（キーなし、行全体をハッシュ） | 26.2 ms、19.2 MB、300,045 allocs | 13.0 ms、43 KB、45 allocs |
- 受け入れ条件:
  - [x] ベンチマーク（10 万行程度）を追加し、改善前後の割り当て数と時間を記録する
  - [x] 出力はバイト単位で変わらない（既存のテストが通る）

## B-018 [done|P3] 文字列キーの ORDER BY がインデックスを使えない影響を測る
- 概要: 文字列キー（`char` / `varchar` / `text` 系）は `ORDER BY CAST(col AS BINARY)` で並べる。列に式を掛けるので、インデックス順では返せず filesort になる可能性がある（`EXPLAIN` で未確認）。想定規模では問題ないが、B-044 の前に影響を把握しておく。
- 前提: コードは変えない（測定と記録だけ）。測定の詳細は設計書 11 節の「文字列キーの `ORDER BY`」に書いた。
- 結果: **filesort になるが、影響は小さい。対応は不要**。`CHAR(32)` の主キー（MD5）の表（`task sample:big` の `str_short`）を、8.4 で 10 万行と 100 万行、8.0 で 10 万行測った。`EXPLAIN` は `type=ALL, Extra=Using filesort`（予想どおり）で、素の `ORDER BY k`（`type=index`、並べ替えなし）より、10 万行で約 0.02 秒（0.09 → 0.11 秒）、100 万行で約 0.16〜0.2 秒（0.55 → 0.71 秒。約 30%）遅い。整数キーの主キーの表と `mysqldance` 全体で比べると、100 万行で 0.57 秒と 1.03 秒（行の中身も違うので、`ORDER BY` だけの差ではない）。並べ替えは既定の `sort_buffer_size` に収まらず、マージを繰り返す（`Sort_merge_passes` が 10 万行で 7、100 万行で 66。`Created_tmp_disk_tables` は 0）。ディスクの使用量とメモリの使用量は測っていない。8.0 も 8.4 と同じ傾向。
  - 代替案: (1) `ORDER BY k COLLATE utf8mb4_bin` は、列の照合順序が違うとインデックスが使えず、同じ filesort（0.73 秒）で、改善しない。(2) 列がもともと**バイト順の NO PAD の照合順序**（`utf8mb4_0900_bin`、`binary` / `varbinary`）なら、`CAST` を省けばインデックスで返り（100 万行で 0.51 秒）、速い。ただし `utf8mb4_bin` のような **PAD SPACE の `*_bin` は不可**: `'a'`、`'a\t'`、`'a!'` を 8.4 で並べると `61` が `6109` の後ろに来て、バイト順（`61`、`6109`、`6121`）と違う。決定性（バイト順）を壊すので、省いてよいのは NO PAD のものだけ。(3) 影響が小さいので、(2) は入れない（効くのは列がすでに NO PAD の `_bin` の表だけで、列の照合順序の判定が増える）。必要になったら別項目にする。
- 受け入れ条件:
  - [x] 10 万行・100 万行の文字列主キーのテーブルで `EXPLAIN` と所要時間を記録する
  - [x] 影響が大きい場合の代替案（バイナリ照合順序の指定など）を検討して結果を書く（影響は小さいので入れない。検討した案と理由を上に書いた）

## B-019 [done|P3] テーブルごとのクエリ数を減らす
- 概要: `Tables` はテーブルごとに `SHOW CREATE TABLE` と `SELECT ... LIMIT 0`（型名の取得）を実行し、`Views` は `listTables` をもう一度実行する。テーブルが数十を超えると往復の回数が目立つ。
- 前提: 型名は mysql ドライバの `DatabaseTypeName`（`fields.go`）の値で、`sqlvalue.Literal` と SQLite / Postgres 側の出力が使う。`DATA_TYPE` と `COLUMN_TYPE`（`unsigned` の判定）から同じ名前に写像し、写像にない型は従来どおり `SELECT ... LIMIT 0` で取る（黙って別の名前にしない）。`listTables` の使い回しは `Use` で DB を切り替えたときに捨てる。
- 結果: `listTables` の結果を `Snapshot` が DB ごとに 1 回だけ読んで持つ（`Use` で捨てる）。型名は `information_schema.COLUMNS` の `DATA_TYPE` / `COLUMN_TYPE` から写像する（`catalogTypeNames`）。1 テーブルあたりの問い合わせは `SHOW CREATE TABLE` の 1 回だけ（`TestListTablesIsReadOnce`。以前は `LIMIT 0` を含めて 2 回で、`Views` と `Defs` も一覧を読み直していた）。写像は全型の列を持つ表で、ドライバの名前と列ごとに比べた（`TestTableInfoColumnTypes`）。TEXT / BLOB は 4 つの大きさとも 1 つの名前（`TEXT` / `BLOB`）になる。写像にない型（MariaDB の `UUID` など）は、その表だけ `LIMIT 0` に戻る。詳細は設計書 11 節。MySQL 8.0 / 8.4 と MariaDB 10.11 で確認した。5.7 / 5.6 は未確認。
- 受け入れ条件:
  - [x] `listTables` の結果を使い回し、`Tables` / `Views`（と `Defs`）で 1 回にする
  - [x] 型名を `information_schema` の `DATA_TYPE` / `COLUMN_TYPE` から求める。全型を含む表で、ドライバの `DatabaseTypeName` と一致することを統合テストで確かめる
  - [x] 写像にない型は `LIMIT 0` に戻る。写像できない型があれば、その理由を設計書に書く

## B-020 [done|P2] 重複した `quoteIdent` を 1 か所にまとめる
- 概要: 同じ実装の `quoteIdent` が `source`、`datafile`、`schemafile` に 1 つずつある（3 か所）。識別子のクォートは安全性に関わるので、修正が片方だけに入る事故を防ぐ。
- 結果: `sqlvalue.QuoteIdent` に集約した。`dump` の統合テスト用の `quote` も同じ関数に置き換えた。
- 受け入れ条件:
  - [x] 1 か所に集約し、3 パッケージがそれを使う
  - [x] バッククォートを含む識別子のテストを 1 か所に集める

## B-021 [done|P2] `Snapshot` の隠れた状態をなくす
- 概要: `Warnings()` は直前の `Tables()` の呼び出し結果に依存する。`Rows` は `Tables` が埋める `s.columns` のキャッシュに依存し、無ければ読み直す。呼び出しの順序を間違えると、警告が空になったり余計なクエリが走ったりする。
- 結果: `Tables` が `([]TableInfo, []string, error)` を返す。キーの列の型は `TableInfo.OrderByTypes` に持たせ、`Snapshot` から `warnings` と `columns` を除いた。`Rows` はカタログを読まない。キーの型が欠けていると、照合順序で並べずにエラーにする。
- 受け入れ条件:
  - [x] `Tables` が警告を戻り値として返す（`Warnings()` を廃止する）
  - [x] キーの列の型を `TableInfo` に持たせ、`Rows` から `s.columns` への依存をなくす
  - [x] 既存のテストが通る

## B-023 [done|P3] 別の DB を参照するビューの復元順を検証する
- 概要: `Views` の依存取得は `TABLE_SCHEMA = 対象 DB` に限られ、別の DB のテーブルやビューを参照するビューは依存として扱わない。複数 DB を同じディレクトリに入れると、復元はファイル名の辞書順なので、参照先の DB が後に来ると `CREATE VIEW` が失敗する可能性がある（未確認）。B-003 とは別に、この制約を確認して README に書くか、警告を出す。
- 前提: 参照先の DB がファイル名順で先か後かは判定せず、`--target mysql` で、別の DB を読むビューごとに常に警告する（復元先の状態は分からないため）。システムスキーマ（`mysql` / `sys` / `information_schema` / `performance_schema`）の参照は対象外。復元の順は変えない。
- 結果: 失敗することを実機で確認した（参照先が後に来ると `CREATE VIEW` が `Error 1049 Unknown database`。先なら通る。`TestViewReadingAnotherDatabase`）。`schemafile.View.Reads` に読む DB を持たせ、`MySQL` ライタが `view `v` reads database `d2`: ...` を警告する。8.0.13 以降は `VIEW_TABLE_USAGE`、MariaDB / 5.7 / 5.6 は `VIEW_DEFINITION` の文字列探索（`information_schema.SCHEMATA` の DB 名ごと）で求める。README の「Limitations」に書いた。MySQL 8.0 / 8.4、MariaDB 10.11 / 11.4、MySQL 5.7.44 で確認した。5.6 は未実行。詳細は設計書 11 節。
- 受け入れ条件:
  - [x] 2 つの DB にまたがるビューを実機で復元して、失敗するかを確認する
  - [x] 失敗する場合は、ダンプ時に警告を出し、README の「Limitations」に書く

## B-024 [done|P3] パスワードファイルのパーミッションを検査する
- 概要: `--password-file` はパーミッションを見ずに読む。他のユーザーが読めるファイルなら警告を出す。環境変数 `MYSQL_PWD` は、同じホストの他のプロセスから見える場合があることを README に書く。
- 前提: 警告だけで実行は続ける（失敗にしない）。見るのはグループ・他ユーザーの読み取りビット（`0o044`）。警告にパスワードは含めない。Windows のモードビットは意味を持たないので検査しない。
- 結果: `readPasswordFile`（`cmd/mysqldance/main.go`）が、開いたファイルのモードを見て、グループまたは他ユーザーが読める（`0o044`）ときに `WARN` 記録を出す。ファイル名とモードだけを含み、内容は含まない。実行は続ける。Windows では検査しない。README の `--password-file` の行、使い方の注意（`MYSQL_PWD` は同じホストの他のプロセスから見える場合がある）、「Warnings」節に書いた。`TestParseArgsPasswordFileMode`。
- 受け入れ条件:
  - [x] グループまたは他ユーザーが読めるパスワードファイルを指定したときに警告（`WARN` 記録）を出し、実行は続ける
  - [x] 所有者だけが読めるファイルでは警告を出さない
  - [x] README の使い方に `MYSQL_PWD` の注意を追記する

## B-025 [done|P1] GitHub Actions で lint とテストを実行する CI を作る
- 概要: `wtnb75/mcprt` の `branch.yml` / `main.yml` と同じ構成にする。`.github/workflows/branch.yml`（`main` 以外へのプッシュ）と `main.yml`（`main` へのプッシュ）を作り、`wtnb75/actions/golang@v1`（gofmt、`go vet`、golangci-lint）と `wtnb75/actions/gotest@v1`（カバレッジ付きの `go test`、レポート）を使う。他の action は参照元と同じく SHA で固定し、`permissions` は `contents: read` から始める。`workflow_dispatch` も付ける。
- 前提: 参照元の `docker` / `deploy` ジョブは含めない（B-028、B-029 で扱う）。`wtnb75/actions/*` は参照元と同じく `@v1` で参照し、直接使う外部 action（`actions/checkout`）は SHA で固定する。Go のバージョンは `wtnb75/actions/golang` の既定（stable）に任せる。ブランチ用と `main` 用は、後で `main` 用にだけ公開処理（B-029）を足すため、別ファイルにする。
- 受け入れ条件:
  - [x] ブランチへのプッシュで、フォーマット・`go vet`・lint・単体テストが実行され、失敗したら CI が失敗する
  - [x] カバレッジの要約がジョブのサマリーに出る
  - [x] action は SHA で固定し、バージョンをコメントに残す
  - [x] README にバッジを追加する

## B-026 [done|P1] CI で MySQL 8.0 / 8.4 に対する統合テストを実行する
- 依存: B-025
- 概要: 統合テストは `MYSQLDANCE_TEST_DSN` があるときだけ動く。手元では `task test:integration` が Docker で起動するが、CI ではジョブの `services`（またはマトリクス）で MySQL 8.0 と 8.4 を起動して同じテストを実行する。参照元の `mcprt` には統合テストがないため、この部分は参照できず、新規に設計する。
- 前提: 再利用可能な workflow（`.github/workflows/integration.yml`、`workflow_call`）に統合テストのジョブを置き、`branch.yml` と `main.yml` の両方から呼ぶ。MySQL は `services` で起動し、`mysqladmin ping` のヘルスチェックで待つ。統合テストが skip されたら（`MYSQLDANCE_TEST_DSN is not set`）ジョブを失敗させる。
- 受け入れ条件:
  - [x] 8.0 と 8.4 のそれぞれで統合テストが実行される（マトリクス）
  - [x] MySQL の起動を待ってからテストを始める（ヘルスチェック）
  - [x] 統合テストが skip されていないことを CI のログで確認できる

## B-027 [done|P2] タグでリリースする workflow を作る
- 概要: `mcprt` の `tag.yml` に倣う。`v*` タグのプッシュで `goreleaser release --clean` を実行し、B-032 の設定に従ってバイナリ、チェックサム、変更履歴を GitHub Releases に出す。`permissions` は `contents: write` が必要。`fetch-depth: 0` で履歴を全部取る（変更履歴の生成に必要）。他の action は SHA で固定する。
- 前提: Docker 関連の step（buildx、ghcr.io へのログイン）と `packages: write` は B-028 で決めるので入れない。Go のバージョンは `go.mod` から取る（`actions/setup-go` の `go-version-file`）。goreleaser は `goreleaser/goreleaser-action` で、バージョンを `2.17.0` に固定する。テストタグ `v0.0.0-test` を push して Releases に 6 つのアーカイブと `checksums.txt` が出ること、チェックサムが一致することを確かめ、タグとリリースを削除した。
- 受け入れ条件:
  - [x] `v*` タグのプッシュで Releases にバイナリとチェックサムが出る
  - [x] テスト用のタグ（例: `v0.0.0-test`）で動作を確認してから、そのタグとリリースを削除する

## B-028 [done|P3] コンテナイメージを GitHub Container Registry に公開する
- 依存: B-027
- 概要: `mcprt` は `Dockerfile` と goreleaser の `dockers_v2`（linux/amd64、linux/arm64、`ghcr.io`）で公開している。mysqldance も同じ形にするか、そもそもイメージが必要かを決める。必要なら、ブランチと `main` では `branch.yml` / `main.yml` のように `goreleaser build --snapshot` の成果物からイメージを作って push し、タグではリリースと同時に push する。
- 確定した仕様:
  - 結論: イメージは公開する（`docker run` で CLI を使え、`docker-entrypoint-initdb.d` 向けの出力を作る用途に合う）。
  - 名前は `ghcr.io/wtnb75/mysqldance`。ベースは `gcr.io/distroless/static:nonroot`（CA 証明書入り・シェルなし。静的バイナリなので足りる）。goreleaser の `dockers_v2` で linux/amd64・linux/arm64 を作る。
  - push は `main` とタグのみ。`main` は `:main`、タグは `:<version>` と `:latest`（プレリリースには `:latest` を付けない）。ブランチでは push せず、イメージのビルドだけ確認する。
  - 認証は `GITHUB_TOKEN`（`packages: write`）。`main` の公開は、OSS 版の goreleaser に `--nightly` が無いため、`goreleaser release --snapshot` が作るアーキテクチャ別のイメージに `:main-<arch>` を付けて push し、`docker buildx imagetools create` で `:main` にまとめる（`image.yml`、`branch.yml` と `main.yml` から呼ぶ再利用 workflow）。
- 受け入れ条件:
  - [x] イメージが必要かどうかを決めて、この項目に結論を書く（不要なら削除する）
  - [x] 必要な場合、マルチアーキテクチャのイメージが `ghcr.io` に出る
  - [x] ブランチへのプッシュで、イメージのビルドが確認される（push はしない）
  - [x] README にイメージの使い方を書く
- 結果: `Dockerfile`（distroless/static:nonroot）、`.goreleaser.yaml` の `dockers_v2`、再利用 workflow `image.yml` を追加した。このブランチから一時的に `:b028-test` を push し、マニフェストに linux/amd64 と linux/arm64 が入ること、pull して `--version` が動くことを確かめた（`main` 用の経路）。**実際の `:main` と、タグ（`:<version>` / `:latest`）の push は、マージ時点では GitHub 上で動かしていない**。最初の `main` への push と最初のタグで確かめる。

## B-029 [done|P3] カバレッジを GitHub Pages で公開する
- 依存: B-025
- 概要: `mcprt` の `main.yml` のように、`gotest` の `html-output-dir` に出した HTML を `wtnb75/actions/merge-pages@v1` でまとめ、`actions/deploy-pages` で `main` へのプッシュのたびに公開する。Pages の有効化はリポジトリの設定で行う。
- 前提: Pages は有効化済み（`build_type: workflow`）。`main.yml` の `test` ジョブに `merge-pages` / `configure-pages` を足し、`test` に依存する `deploy` ジョブで公開する（統合テストは待たない）。カバレッジは単体テストのもの。公開先は `https://wtnb75.github.io/mysqldance/coverage/`。README にバッジやリンクは置かない（外部サービスに頼らず、ページは URL で直接開く）。
- 受け入れ条件:
  - [x] `main` へのプッシュでカバレッジの HTML が Pages に公開される（ブランチからの `workflow_dispatch` で公開まで通ることを確認した。`main` のプッシュでの実行は未確認）

## B-030 [done|P3] 手動実行の自動修正・依存更新 workflow を作る
- 依存: B-025
- 概要: `mcprt` の `fix.yml`（`wtnb75/actions/gofix@v1`）と `update-deps.yml`（`wtnb75/actions/goupdate@v1`）に倣い、`workflow_dispatch` で手動実行する。実行するとテストを通したうえで PR を作る（`contents: write` と `pull-requests: write` が必要）。`update-deps.yml` は #78 で追加済みなので、残りは `fix.yml`。既定の `GITHUB_TOKEN` で作った PR のブランチは push イベントを起こさず `branch.yml` が自動では走らないため、PR 上の CI は自動起動にしない（PAT や `workflow_dispatch` の連鎖は入れない）。PR を開いたら、そのブランチで `branch.yml` を手動実行して、統合テストを含む CI を確かめる。
- 受け入れ条件:
  - [x] `fix.yml` を `workflow_dispatch` で手動実行でき、`contents: write` と `pull-requests: write` だけを持つ
  - [x] `fix.yml` は、`go fix` / `gofmt` / `go vet` / lint / 単体テスト（`-v ./...`）を通ったときだけ PR を作る
  - [x] PR 上の CI は自動起動しない。統合テストが必要な更新は、PR のブランチで `branch.yml`（B-026 の統合テストを呼ぶ）を手動実行して検証する。この手順を `README.md` か `CLAUDE.md` に書く

## B-032 [done|P2] goreleaser の設定ファイルを作る
- 概要: `mcprt` の `.goreleaser.yaml` に倣って、リポジトリ直下に `.goreleaser.yaml`（version 2）を作る。`project_name: mysqldance`、`main: ./cmd/mysqldance`、`CGO_ENABLED=0`、linux・darwin・windows × amd64・arm64、`ldflags: -s -w`、アーカイブは tar.gz（windows は zip）、`checksums.txt`、スナップショットのバージョン名（`{{ .Version }}-SNAPSHOT-{{ .ShortCommit }}`）、変更履歴（`feat:` は Features、`fix:` は Bug fixes、その他は Others。`docs:` `test:` `chore:` は除外）。`before` で `go mod tidy` を実行する。バージョンを表示するため、`main` に `version` / `commit` の変数と `--version` を追加し、`ldflags` の `-X main.version=...` で渡す（現状は無い）。コンテナイメージ（`dockers_v2`）は B-028 で決めるので、この項目には入れない。
- 前提: `--version` は stdout に `mysqldance <version> (commit <commit>)` を 1 行出して終了コード 0 で終わる。ldflags を渡さないビルドの既定値は `dev` と `unknown`。
- 受け入れ条件:
  - [x] `goreleaser check` が通る
  - [x] `goreleaser build --snapshot --clean` で、全ての OS・アーキテクチャのバイナリが `dist/` にできる
  - [x] `mysqldance --version` で、ビルド時に渡したバージョンとコミットが表示される
  - [x] ローカルで試せるよう、`Taskfile.yml` に `task snapshot`（`goreleaser build --snapshot --clean`）を追加する

## B-033 [done|P2] `source` が型付きのレコード値を返すようにする
- 概要: MVP の `source.Rows` は値を SQL リテラル文字列にして返す（設計書 8 節の「型付きのレコード値」からの意図的な逸脱）。他 DBMS 出力の前提として、列の型情報つきの型付き値を返す形にする。MySQL 向けのリテラル化は `sqlvalue` に残し、出力のバイト列は変えない。
- 結果: `sqlvalue.Value`（型名・バイト列のコピー・NULL）を足し、`Rows` が `[][]sqlvalue.Value` を返す。`dump` が `sqlvalue.Literals` で MySQL のリテラルにしてから `datafile` に渡す。`datafile` のテストは変更なし。コンパイルのため、テストのヘルパー `rowsOf` だけがリテラルに変換するようにした。
- 受け入れ条件:
  - [x] `source.Rows` が型付き値を返し、`sqlvalue` がそれを MySQL のリテラルにする
  - [x] 既存の単体・統合テストが変更なしで通り、出力はバイト単位で同一である

## B-034 [done|P2] ライタをインターフェースにして差し替えられるようにする
- 依存: B-033
- 概要: ライタは MySQL 向けの `datafile` / `schemafile` だけで、`dump` がそれを直接呼ぶ。出力ライタをインターフェースにし、MySQL 向けをその実装の 1 つにする（設計書 8 節）。他 DBMS のライタは別項目（B-035、B-036）で足す。
- 結果: 新パッケージ `internal/writer` に `Writer`（`WriteSchema`、`DataParts`）と MySQL 向けの実装 `MySQL` を置いた。`dump` は `Options.Writer`（nil なら `Options.Data` から作る MySQL 向け）経由で書く。両方を指定するとエラー、`DataParts` が 0 件を返してもエラー。MySQL 向けの出力はバイト単位で同一。
- 前提: インターフェースと MySQL 向けの実装は新パッケージ `internal/writer` に置く。値のリテラル化、行の分割、ビューの並べ替え、`AUTO_INCREMENT` / `DEFINER` の除去は MySQL 向けの実装に移し、`dump` には残さない。ファイル名・暗黙のステージング・古いファイルの削除は `dump` に残す。フラグは変えない（DBMS を選ぶフラグは B-035）。
- 受け入れ条件:
  - [x] ライタのインターフェースを定義し、`dump` がそれ経由で書く
  - [x] MySQL 向けの出力はバイト単位で変わらない（既存のテストが通る）

## B-035 [done|P2] PostgreSQL 向けの出力に対応する
- 依存: B-034
- 概要: PostgreSQL 向けのライタを足す。boolean への変換、外部キーを後付けする順序、識別子のクォートなどの方言差を扱う（設計書 12 節）。
- 前提（仕様確定）: フラグは既存の `--target` に値 `postgres` を足す。MySQL の DB 1 つは PostgreSQL の同名スキーマ 1 つに対応させる（`CREATE SCHEMA IF NOT EXISTS` と `SET search_path`）。`TINYINT(1)` は `boolean`（0/1 以外の値があればエラーにする）、他の `TINYINT` は `smallint`。テーブル定義は SQLite と同じく `Schema.Defs` の構造から組み立てる。ビューは SQLite と同様に警告して出力しない（変換は別項目）。PostgreSQL に写せない定義は黙って落とさず警告かエラーにする。外部キーは全データの後に適用する（復元順に依存しないよう、データファイルの後ろに並ぶファイルへ分ける）。検証は Docker の `postgres:17` と、テスト専用の依存 `pgx`（環境変数 `MYSQLDANCE_TEST_PG_DSN` があるときだけ動く）で行い、`task test:integration` に含める。
- 結果: `--target postgres` を足した。`writer.Postgres` が MySQL の DB 1 つを同名のスキーマに写し、`<db>.00-schema.sql`（`CREATE SCHEMA` とテーブル、インデックス）、`<db>.10-data.<table>.sql`（1 ファイル 1 トランザクション）、`<db>.90-constraints.sql`（外部キー）を書く。外部キーは全データの後に適用するため、`naming.ConstraintsFile` と、`writer.ConstraintWriter`（任意のインターフェース）を足し、`dump` が書き出す。各ファイルは単独のセッションで動くよう自分で `search_path` などを設定する。定義は `TableInfo.Def`（`dump` が `NeedsDefs` のライタにだけ渡す）から組み立てる。`datafile.WriteStatements` は識別子のクォートを引数で受ける。PostgreSQL に入らない値（`TINYINT(1)` の 0/1 以外、NUL、0 や欠けた日付、年 0）と 63 バイトを超える名前はエラーにする。実機の確認は Docker の `postgres:17` とテスト専用の `pgx`（`MYSQLDANCE_TEST_PG_DSN`）で行い、`task test:integration` が MySQL ごとに PostgreSQL も起動する。公式イメージの `/docker-entrypoint-initdb.d` での復元も手で確かめた。
- 確認: `TINYINT(1) UNSIGNED` は MySQL 8.0 / 8.4 が `tinyint unsigned` と報告するため `smallint` になる（`boolean` は素の `TINYINT(1)` / `BOOLEAN` のみ）。
- 受け入れ条件:
  - [x] `--target postgres` で PostgreSQL 向けに出力でき、実機にリストアして行数と値が一致する
  - [x] 出力は決定的である（2 回の出力がバイト単位で一致する）
  - [x] `--target` の値 `postgres` を追加し、README に書く（ビューを出力しないことなども書く）

## B-036 [done|P2] SQLite 向けの出力に対応する
- 依存: B-034
- 概要: SQLite 向けのライタを足す。型の変換や、制約の書き方などの方言差を扱う（設計書 12 節）。出力先を選ぶフラグは B-035 で追加するものを使う。B-035 と並行して進めるなら、先に入ったほうのフラグ定義に合わせる。
- 前提（仕様確定）: フラグは `--target mysql|sqlite`（既定 `mysql`、不明な値はエラー）。B-035 は値 `postgres` を足す。テーブル定義は `information_schema` から構造（列の型・NULL 可否・既定値、主キー、UNIQUE、外部キー、通常のインデックス）で読み、SQLite の DDL を組み立てる（`SHOW CREATE TABLE` は解析しない）。ビューは MySQL の `SELECT` 文が SQLite でそのまま通らないため、警告を出して出力しない（変換は B-062）。SQLite に写せない定義（生成列など）は黙って落とさず、警告かエラーにする。実機の検証には純 Go の `modernc.org/sqlite` をテスト専用の依存として足す（`sqlite3` コマンドはこの環境にない）。
- 結果: `--target mysql|sqlite` を足した。`source.Snapshot.Defs` が `information_schema` から列・インデックス・外部キー・CHECK の名前を構造で読み、`writer.SQLite` が SQLite の DDL と `INSERT` を書く。構造が要るライタだけが `Writer.NeedsDefs()` で `true` を返し、MySQL の出力と読み出しは変わらない。値は `sqlvalue.SQLiteLiteral` で書く（`DECIMAL`・`BIGINT UNSIGNED`・`BIT(64)` は `TEXT`、行の途中の改行は `char(10)` の連結、改行が 100 を超える値は 16 進の `CAST`）。警告は `Schema.Warn` 経由で `dump` のログに出る。実機の SQLite は純 Go の `modernc.org/sqlite`（テスト専用）で確認した。
- 受け入れ条件:
  - [x] `--target sqlite` で SQLite 向けに出力でき、実機の SQLite にリストアして行数と値が一致する
  - [x] 出力は決定的である（2 回の出力がバイト単位で一致する）
  - [x] `--target` のフラグを追加し、README に書く（ビューを出力しないことも書く）

## B-037 [done|P2] MariaDB の MySQL との差異を実機で確かめる
- 概要: 設計書 12 節に挙げた MariaDB の差異（`SHOW CREATE TABLE` の既定値の書式、照合順序、JSON が `LONGTEXT` + `CHECK`、シーケンス、`VIEW_TABLE_USAGE` がないことなど）は記憶ベースで未確認。実機で確かめ、対応の方針を決める。この項目はコードを変えず、調査結果を設計書に書く。
- 結果: MariaDB 10.11.19 と 11.4.13 を、MySQL 8.4.13 と並べて確認し、設計書 11 節に書いた。現在のバイナリは `show_create_table_verbosity` で失敗する。`VIEW_TABLE_USAGE` は両方ない。`COLUMN_DEFAULT` の読み方（`"NULL"` の文字列、引用符つき、式）が違い、`SEQUENCE` / `SYSTEM VERSIONED` のテーブルは黙って落ちる。方針は `dialect` に集約する。B-038 の受け入れ条件を結果に合わせて直した。
- 受け入れ条件:
  - [x] MariaDB の実機（LTS 版 1 つ以上）で、各差異が実際にあるかを確かめる
  - [x] 結果と、`dialect` に集約する方針を設計書に書く
  - [x] 実装の項目（B-038）の受け入れ条件を、結果に合わせて直す

## B-038 [done|P2] MariaDB に対応する
- 依存: B-037
- 概要: B-037 の調査結果（設計書 11 節）に基づき、MariaDB 向けの `dialect` を足して `dialectFor` の「MariaDB は対象外」のエラーを外す。「バージョン差」ではなく「DBMS の方言差」として扱い、バージョン依存の処理を 1 か所にまとめる方針を方言差にも広げる（設計書 10.5 節）。`dialect` は SQL 文字列だけでなく、セッション設定、ビュー依存の取得、既定値の読み方も持つように広げる。
- 確定した仕様: MariaDB の最小バージョンは設けない（MariaDB と名乗るサーバーはバージョンで拒否しない。確認したのは 10.11 と 11.4 だけで、README に書いた）。`SELECT VERSION()` と `dialectFor` を `SET` より先に行い、セッション設定は `dialect` が持つ。`SEQUENCE` / `SYSTEM VERSIONED` はエラーにする（出力しない）。
- 受け入れ条件:
  - [x] `SET SESSION show_create_table_verbosity` を MySQL だけに適用し、MariaDB 10.11 と 11.4 の両方でスナップショットを開始できる（今は `Unknown system variable` で失敗する）
  - [x] ビュー依存を `VIEW_TABLE_USAGE` なしで取得できる（`VIEW_DEFINITION` の解析など。方式は実装者が決める）。依存したビューが先に来ない並びにならない
  - [x] `COLUMN_DEFAULT` を方言ごとに読む。MariaDB の文字列 `"NULL"` は既定値なし、引用符つきの文字列は引用を外す、式（`current_timestamp()`、`uuid()` など）は式として扱う。SQLite / PostgreSQL 向けの出力に反映される
  - [x] `TABLE_TYPE` が `BASE TABLE` / `VIEW` 以外（`SEQUENCE` / `SYSTEM VERSIONED`）のものを黙って落とさない。方針は「エラーにする」（出力はしない）。ダンプの検査の段階で、古いファイルを消す前に失敗し、テーブル名と種別をエラーに書く。README に書く
  - [x] MariaDB の実機（10.11 と 11.4）で、既存の統合テスト全体（MySQL 固有のテキストを前提にするものは、テスト専用の判定で skip）と、MariaDB 専用の往復テスト（ダンプ → MariaDB への復元 → 行数・値の一致）が通る。`task test:integration:mariadb` で実行する（`task test:integration` の既定には含めない）
  - [x] `dialect` 以外のコードに MariaDB 固有の分岐を入れない
  - [x] README の対象バージョンと、MariaDB の出力は MySQL に流せない（照合順序など）注意を更新する

## B-039 [done|P2] MySQL 5.7 の 8.0 との差異を実機で確かめる
- 概要: 5.7 には `VIEW_TABLE_USAGE` と `INVISIBLE` 列がなく、`CREATE TABLE` の出力形式にも差がある（`dialect.go` のコメントにも記載）。古いバージョンのデータを持ってきたい意向がある（設計書 10.5 節）。実機で差異を確かめ、対応の方針を決める。この項目はコードを変えず、調査結果を設計書に書く。
- 結果: MySQL 5.7.44 を 8.4.13 と並べて確認し（`show_create_table_verbosity` だけ 5.7.21 でも）、設計書 11 節に書いた。`VIEW_TABLE_USAGE` がなく、B-038 の `viewDefinitions` がそのまま使える。`EXTRA` に `DEFAULT_GENERATED` が付かないので、`DEFAULT CURRENT_TIMESTAMP` が SQLite 向けでは固定の文字列 `'CURRENT_TIMESTAMP'` になり、PostgreSQL 向けでは落ちる。外部キーの規則が `RESTRICT`（8.x は `NO ACTION`）。`show_create_table_verbosity` は 5.7.22 から。データはバイト単位で一致し、5.7 の出力は 5.7 と 8.4 に復元できた。方針は `dialect` に集約する。B-040 の受け入れ条件を結果に合わせて直した。
- 受け入れ条件:
  - [x] 5.7 の実機で、ビュー依存の取得、生成列、`SHOW CREATE TABLE` の差異を確かめる
  - [x] 結果と対応の方針（ビュー依存解決のフォールバックなど）を設計書に書く
  - [x] 実装の項目（B-040）の受け入れ条件を、結果に合わせて直す

## B-040 [done|P2] MySQL 5.7 に対応する
- 依存: B-039
- 概要: B-039 の調査結果（設計書 11 節）に基づき、5.7 向けの `dialect`（`mysql57`。`mysql8` を元にした差し替え）を足して `dialectFor` の「8.0 以上が必要」のエラーを 5.7 まで緩める。確認した版は 5.7.44 だけ。5.6 以前は対象外のまま拒否する。
- 受け入れ条件:
  - [x] `viewDeps` を `viewDefinitions` にして、5.7 の実機（5.7.44）で `VIEW_TABLE_USAGE` なしにビューの依存順が取れる（2 段のビューで確認する）
  - [x] セッション設定から `show_create_table_verbosity` を外し、5.7.21 以前（`Unknown system variable`）でもスナップショットを開始できる（5.7.21 と 5.7.44 で確認する）
  - [x] `TIMESTAMP` / `DATETIME` の `DEFAULT CURRENT_TIMESTAMP[(n)]` を式として読む（5.7 は `EXTRA` に `DEFAULT_GENERATED` が付かない）。`--target sqlite` / `postgres` の出力が、8.4 と同じ `DEFAULT CURRENT_TIMESTAMP` になる。`varchar` の `DEFAULT 'CURRENT_TIMESTAMP'` は文字列のまま
  - [x] 外部キーの `ON UPDATE` / `ON DELETE` を書かない場合の規則（5.7 は `RESTRICT`、8.x は `NO ACTION`）は、**揃えずにサーバーの報告をそのまま出す**（決定。どちらも SQLite と PostgreSQL でロードできる）。5.7 の `RESTRICT` が `--target sqlite` / `postgres` の出力にそのまま出るテストと、「同じスキーマでも版で出力が変わる」旨の README の記述を足す
  - [x] 5.7.44 の実機で統合テストが通る（`task test:integration:mysql57` のような専用タスクで実行する。イメージは amd64 のみなので `--platform linux/amd64` で起動する。`task test:integration` の既定には含めない）。MySQL 固有のテキストを前提にするテストは、テスト専用の判定で skip する（MariaDB と同じ）
  - [x] 5.7 の出力（`--target mysql`）を新しい 5.7 と 8.4 に復元して、行数と値が一致する往復テストがある
  - [x] `dialect` 以外のコードにバージョン固有の分岐を入れない
  - [x] README の対象バージョンと、5.7 の注意（`int(11)` や `latin1` など書式がそのまま出ること、確認した版が 5.7.44 だけであること）を更新する

## B-041 [done|P2] 複数接続で同一スナップショットを揃える方式を実機で検証する
- 概要: 並列取得では複数接続が同じ時点を見る必要がある。設計書 6 節の案（`FLUSH TABLES WITH READ LOCK` で位置を固定してから、各接続でスナップショットを開始する）が、必要な権限やロック時間を含めて実用になるかを実機で確かめる。この項目は方式の検証だけで、並列化はしない。
- 結果: MySQL 8.0 と 8.4 で確かめ、設計書 6.1 に書いた。ロック中に全接続でスナップショットを開始すると同一時点になる（ロックなしの対照実験では食い違う）。権限は `RELOAD`（ロック）と `SELECT`（スナップショットと読み出し）。止める時間は、ロックの取得待ち（実行中の長い文を待つ）と開始時間で、InnoDB だけなら全接続の開始後に解放できる。MyISAM などはスナップショットに入らないので、ロックを持ち続ける。検証は `internal/source/parallel_snapshot_test.go`（統合テスト）。
- 受け入れ条件:
  - [x] 8.0 と 8.4 の実機で、複数接続が同一時点の内容を読めることを確かめる
  - [x] 必要な権限、書き込みを止める時間、InnoDB 以外のテーブルへの影響を記録する
  - [x] 採用する方式を設計書に書く

## B-042 [done|P2] テーブル単位の並列取得に対応する
- 依存: B-041
- 概要: B-041 で決めた方式で、テーブルを複数の接続で並列に取得する。取得部はテーブル単位で独立に呼び出せる構造にしてあることが前提（設計書 8 節）。
- 確定した仕様:
  - フラグは `-j, --jobs N`（1〜64）。既定は 1 で、今の `source.Open` と同じ経路・同じ権限（RELOAD 不要）。
  - 2 以上のときは、ロック用 1 接続と読み出し N 接続（設計書 6.1）。InnoDB だけならスナップショット開始後に `UNLOCK TABLES`、非 InnoDB があれば `Close` まで保つ。常に `FLUSH TABLES WITH READ LOCK` を使うので RELOAD が要る。無いときは、RELOAD と `--jobs 1` を挙げたエラーで失敗する。
  - 2 以上と `--no-lock` の併用は使い方のエラー（黙って不整合にも、黙って直列にもしない）。
  - 並列にするのは行の読み出し・描画・一時ファイルへの書き出しだけ。スキーマ・メタデータ・警告は今までどおり直列で、出力は並列度によらず同じ（検証は B-043）。
  - N 本のテーブルの全行が同時にメモリに載る（README に書く）。
- 結果: `source.Config.Jobs` と `Snapshot.Readers()`、`dump` のテーブル単位の並列化、`-j/--jobs` を実装した。README の「Parallel reads」に方式・権限・影響を書いた。統合テストは `internal/source/jobs_test.go` と `internal/dump/jobs_test.go`。
- 受け入れ条件:
  - [x] 並列度を指定するフラグを追加し、既定値を決める（既定は 1 か、複数かを README に書く）
  - [x] 並列度を上げても、全テーブルが同一時点の内容になる
  - [x] 失敗または Ctrl-C のときに、全ての接続とトランザクションが閉じる

## B-043 [done|P2] 並列取得の出力が決定的であることをテストする
- 依存: B-042
- 概要: 並列取得でも、出力が並列度によらずバイト単位で同一であることをテストで保証する。ファイルの書き出し順や、警告の出力順が並列度で変わらないことも確認する。
- 仕様:
  - テストの追加だけで、本体の挙動は変えない（挙動が違うと分かった場合だけ、失敗するテストを先に書いて直す）。
  - 対象は MySQL・SQLite・PostgreSQL の全ライタ、複数 DB、`--rows-per-file` での分割、キーなしのテーブル。並列度は 1、2、8。タイミング依存の差を拾うため、並列度 2 以上は複数回ダンプする。
  - 「ファイルの書き出し順」は、出力ディレクトリに現れるファイルの集合と中身で確かめる。一時ファイルの rename 順は、成功したダンプでは観測できないので対象外。
  - 警告は `Options.Log` の全文を並列度ごとに比べる。警告を出すのは SQLite・PostgreSQL ライタの変換警告（ビュー）。`source.Tables` の大きなテーブルの警告は `largeTableRows` が非公開で `dump` から変えられないため、並列度に依らず先頭の接続で直列に出ることの確認は `internal/source` 側のテストにする。
- 結果: 本体は変えていない。`internal/dump/jobs_determinism_test.go`（全ライタ × 並列度 1/2/8、2 DB、分割、キーなし、ビューの警告。並列度 2 以上は 3 回）と、`internal/source/jobs_test.go` の `TestJobsTablesAndWarningsSameAsSerial` を追加した。
- 受け入れ条件:
  - [x] 並列度 1、2、8 で同じ DB をダンプし、全ファイルがバイト単位で一致するテストを追加する
  - [x] 警告の出力順が並列度によらず同じである

## B-044 [done|P2] キーのあるテーブルを行ストリームで書き出す
- 概要: 今は `source.Rows` が全行を `[][]string` に載せてから書く。主キーまたは NOT NULL のユニークキーがあるテーブルは、サーバーが `ORDER BY` で並べるので、読みながら書けるはず。メモリ使用量が行数に比例しないようにする（設計書 12 節）。キーなしのテーブルは別項目（B-045）で、これまでどおり全行をメモリに載せる。
- 確定した仕様: `Writer.DataParts` を、行をストリームで受けて、ファイルが必要になるたびに dump へ頼む形に替える（MySQL・SQLite・PostgreSQL の 3 ライタ）。`--rows-per-file` のときの部品の名前は、総数が分かってから付ける（一時ファイルに書き、テーブルの終わりでリネーム先を決める）ので、名前も内容も変わらない。キーのないテーブルは `Rows` で全行を並べ替えてから同じ書き出しに流す（B-045 で置き換える）。推定 50 万行超の警告は、キーのないテーブルだけに出す。100 万行の実機確認は、環境変数で選んだときだけ走る統合テストにする。合成データの単体テスト（100 万行をライタとステージに流してヒープの上限を確認）は常に走らせる。
- 受け入れ条件:
  - [x] キーのあるテーブルで、メモリ使用量が行数に比例して増えない（100 万行のテーブルで確認する）
  - [x] 出力はバイト単位で変わらない（既存のテストが通る。旧実装との差分テストで、空のテーブル・ファイル境界・INSERT 境界の端も確かめる）
  - [x] 書き込みの途中で読み出しが失敗したときの挙動（部分ファイルの削除）が変わらない（1 ファイルと複数ファイルの両方）
  - [x] 推定 50 万行超の警告は、キーのないテーブルだけに出る。README と設計書の該当箇所を合わせる
- 結果: `source.EachRow` が行を 1 行ずつ渡し、`Writer.NewRowWriter`（`DataParts` の後継）が受けて、`datafile.Stream` が INSERT とファイルの区切りを行の内容だけで決める。`--rows-per-file` の部品は一時ファイルに書き、テーブルの終わりに名前を決める。出力は旧実装と同じバイト列（`internal/datafile/stream_test.go` の差分テスト）。メモリは 100 万行で、合成データの単体テストでは増加ほぼ 0、実機の 100 万行（`MYSQLDANCE_TEST_BIGROWS=1000000`、MySQL 8.0 / 8.4）でもピークが 8.0 で約 4.0 MB、8.4 で約 4.6 MB（行を保持すると約 150 MB）。

## B-045 [done|P3] キーのないテーブルを外部ソートで扱う
- 依存: B-044
- 概要: キーのないテーブルは各行の出力文字列のバイト順で並べるため、全行をメモリに載せてソートしている。大きなテーブルでもメモリを使い切らないように、一時ファイルを使った外部ソートにする（設計書 12 節）。
- 確定した仕様: 新パッケージ `internal/extsort` が、(キー, 値) の組をメモリ上限まで集めて並べ替え、超えたら並べ替え済みの塊（run）を一時ファイルに書き、最後に k 路マージで返す（塊が多すぎるときは多段にマージする）。キーは今までと同じ「各セルの MySQL リテラルをカンマでつないだ文字列」のバイト順で、値は行をそのまま直列化したもの。`source.EachRow` のキーなしの経路をこれに置き換える。一時ファイルは出力ディレクトリ内の `.mysqldance-sort-NNNN.tmp`（`--file-mode` と同じモード。未指定は 0666 を umask で絞る）で、使い終わったらすぐ削除し、失敗時と中断時は `stage.discard` が消す。KILL で残ったものは次の実行の掃き出しが消す。メモリ上限は新フラグ `--sort-memory`（既定 64MiB）で、1 回にメモリへ載せる行のバイト数（キー + 値 + 固定のオーバーヘッド）の目安。`--jobs N` のときは N 本が同時に使うので、全体の上限は最大 N 倍。
- 前提: `--sort-memory` は `64MiB`・`256MiB`・`1GiB` のような単位つきの値と、単位なしのバイト数を受ける。下限は 1MiB（それ未満は使い方のエラー）。推定 50 万行超の警告は、全行をメモリに載せなくなるので、文面を「ディスクにあふれさせて並べ替える」に変える（B-044 で決めた、キーなしのテーブルだけに出す条件は変えない）。100 万行の実機確認は、B-044 と同じく環境変数 `MYSQLDANCE_TEST_BIGROWS` で選んだときだけ走る統合テスト。合成データの単体テストは常に走らせる。
- 結果: `internal/extsort`（メモリ上限まで集めて並べ替え、超えたら塊を一時ファイルに書き、k 路マージで返す。塊が 64 を超えるときは多段）を足し、`source.EachRow` のキーなしの経路をこれに置き換えた。設定は `source.Config.SortFile` / `SortMemory`、`dump.Options.SortMemory`（0 以下は既定の 64MiB）、フラグ `--sort-memory`（1MiB 以上。空は未指定）。一時ファイルは `stage.newScratch`（出力ディレクトリ内の `.mysqldance-sort-NNNN.tmp`、`--file-mode` と同じモード）で、マージし終えた塊からすぐ消し、失敗・中断時は `stage.discard`（ハンドルも閉じる）、KILL で残ったものは次の実行の `sweepTemps` が消す。推定 50 万行超の警告の文面を、一時ファイルを使う内容に変えた。メモリは、合成データの単体テスト（`internal/extsort`、100 万件・上限 4MiB、ヒープのピーク約 3.4MB）と、実機の 100 万行（`MYSQLDANCE_TEST_BIGROWS=1000000`、上限 16MiB、MySQL 8.4、ピーク約 26MB。行を保持すると数百 MB）で確かめた。出力は `TestExternalSortOutputMatchesInMemory`（上限 4KiB で数十個の塊）がメモリ内ソートとバイト単位で一致し、`TestEachRowNoKeySpillsAndMatchesInMemory` が NULL・空文字・バイナリ・重複を含めて一致することを確かめた。失敗時の削除は `TestExternalSortFailureLeavesNoScratchFiles` と `TestStageDiscardClosesScratchFiles`、モードは `TestStageScratchFile`。
- 受け入れ条件:
  - [x] キーのない 100 万行のテーブルで、メモリ使用量に上限がある
  - [x] 出力は従来のメモリ内ソートとバイト単位で同一である
  - [x] 一時ファイルは失敗時にも削除され、パーミッションは出力ファイルより緩くない
  - [x] `--sort-memory` を README の使い方に書き、キーなしのテーブルに関する README と設計書の記述（Limitations、Parallel reads の Memory、50 万行の警告）を合わせる

## B-046 [done|P2] トリガーをダンプする
- 概要: MVP はテーブルとビューだけが対象（設計書 2 節・12 節）。トリガーを `SHOW CREATE TRIGGER` から出力する。出力先のファイル名（例: `<db>.20-triggers.sql`）と、辞書順で「スキーマ → データ → トリガー」の順になる命名を決める。トリガーはデータのロード後に作る（ロード中に動かさないため）。`DEFINER` の扱いはビューに合わせて決める。
- 前提: 出力するのは `--target mysql` だけ。SQLite・PostgreSQL は本体が MySQL の構文なので出力せず、トリガーごとに警告する（README は「どのターゲットでも出さない」としていた）。トリガーのない DB はファイルを作らない。作成時の `sql_mode` はトリガーごとに `SET SQL_MODE` で残し、接続の文字コードは残さない。本体の `;` は `DELIMITER` で区切る（`mysql` クライアント向け。`docker-entrypoint-initdb.d` はこれで流す）。同じテーブル・タイミング・イベントのトリガーは実行順（作成順）に出す。
- 受け入れ条件:
  - [x] トリガーを出力し、復元して定義が一致する
  - [x] ファイル名が辞書順でデータの後ろになり、`naming` の所有判定（`IsOwnedBy`）に含まれる
  - [x] 出力は決定的で、`DEFINER` の扱いを README に書く
- 結果: `naming.TriggersFile`（`<db>.20-triggers.sql`）、`source.Snapshot.Triggers`、`schemafile.WriteTriggers`、任意のインターフェース `writer.TriggerWriter`（MySQL ライタだけが実装）を足し、`dump` が書き出す。`DEFINER` はビューと同じく除く。README と設計書に節を足した。実機の確認は MySQL の統合テスト（復元して `information_schema.TRIGGERS` の定義・実行順・`sql_mode` が一致し、ロード中にトリガーが動かないこと）で行った。

## B-047 [done|P3] ストアドルーチンをダンプする
- 依存: B-046
- 概要: ストアドプロシージャとストアドファンクションを `SHOW CREATE PROCEDURE` / `SHOW CREATE FUNCTION` から出力する。ファイル名の方針は B-046 に合わせる。`DELIMITER` が必要な本体の書き方を決める。
- 前提: ファイル名は `<db>.15-routines.sql`（データの後、トリガーの前。トリガーがルーチンを呼べるため）。出力するのは `--target mysql` だけで、SQLite・PostgreSQL はルーチンごとに警告する。ルーチンのない DB はファイルを作らない。`DEFINER` は除き、作成時の `sql_mode` はルーチンごとに `SET SQL_MODE` で残し、接続の文字コードは残さない（トリガーと同じ）。本体の `;` は `DELIMITER` で区切る（トリガーと部品を共有）。順序はプロシージャ → ファンクション、各々名前のバイト順。
- 受け入れ条件:
  - [x] プロシージャとファンクションを出力し、復元して定義が一致する
  - [x] 本体に `;` を含むルーチンを復元できる
  - [x] 出力は決定的である
- 結果: `naming.RoutinesFile`、`source.Snapshot.Routines`、`schemafile.WriteRoutines`、任意のインターフェース `writer.RoutineWriter`（MySQL ライタだけが実装）を足し、`dump` が書き出す。`DELIMITER` の選び方などは `schemafile` でトリガーと共有した。README と設計書に節を足した。実機の確認は MySQL 8.0 / 8.4 の統合テスト（復元して `information_schema.ROUTINES` / `PARAMETERS` の定義が一致し、`;` を含む本体と `$$` を含む文字列が通り、復元後に呼べること）。5.7 / 5.6 / MariaDB は未確認。

## B-048 [done|P3] イベントをダンプする
- 依存: B-046
- 概要: イベントを `SHOW CREATE EVENT` から出力する。ファイル名の方針は B-046 に合わせる。復元先でイベントスケジューラが動いていると、復元と同時に実行される点の扱い（無効な状態で作るかなど）を決めて README に書く。
- 前提: ファイルは `<db>.25-events.sql`（データ・ルーチン・トリガーの後、制約ファイルの前）。ルーチン・トリガーと同じ作り方（`DROP EVENT IF EXISTS`、`SET SQL_MODE`、`SHOW CREATE EVENT`、`DEFINER` は書かない、`DELIMITER` 区切り、`--target mysql` のみで他は警告）。作成時の `time_zone` をイベントごとに `SET TIME_ZONE` で残す（スケジュールと実行がそのゾーンで読まれるため）。イベントの状態（`ENABLE` / `DISABLE` / `DISABLE ON SLAVE`）は元のまま出力し、復元と同時に実行される点は README に明記する（止めたい場合は復元先で `event_scheduler=OFF`）。順序は名前のバイト順。
- 受け入れ条件:
  - [x] イベントを出力し、復元して定義が一致する
  - [x] 復元時にイベントが勝手に実行されないようにするか、その扱いを README に書く
  - [x] 出力は決定的である
- 結果: `naming.EventsFile`、`source.Snapshot.Events`、`schemafile.WriteEvents`、任意のインターフェース `writer.EventWriter`（MySQL ライタだけが実装）を足し、`dump` が書き出す。`SHOW CREATE` の読み出しは `showCreateColumns` にまとめ、`time_zone` 列も読めるようにした。README に「Events」節を足し、設計書 12 節に記録した。実機の確認は MySQL 8.0 / 8.4 の統合テスト（復元して `information_schema.EVENTS` の定義と状態が一致し、`;` を含む本体、`$$` を含む文字列、別のタイムゾーンと `sql_mode` で作ったイベントが通ること）。5.7 / 5.6 / MariaDB は未確認。権限がなくて列挙されないイベントは B-110 に足した。

## B-049 [done|P3] `source.go` を役割ごとのファイルに分ける
- 依存: B-020, B-021
- 概要: `source.go`（着手時は 1242 行）は、接続の確立、カタログの問い合わせ、行の読み出しが 1 つのファイルにある。`connect.go`、`catalog.go`、`rows.go` などに分ける。関数の中身は変えない。B-020 と B-021 が同じファイルを触るので、その後に行う。
- 前提: `source.go` には型（`TableInfo`、`Snapshot`）と `Readers` だけを残す。`connect.go` は `Config` と定数、接続・ロック・スナップショットの開始、`Use`、`Close`。`catalog.go` は `CreateDatabase` から `Views` まで（カタログの問い合わせ、`SHOW CREATE`、`largeTableRows`）。`rows.go` は `Rows`、`EachRow`、`ORDER BY` と選択リストの組み立て。
- 受け入れ条件:
  - [x] `source` パッケージを役割ごとのファイルに分ける
  - [x] 関数の中身を変えない（差分は移動だけ）
  - [x] 既存のテストが通る
- 結果: `connect.go`、`catalog.go`、`rows.go` を足した。分割の前後で、空行・`package`・`import` を除いた行の多重集合が一致することを確かめた（移動だけで、行の追加・削除・変更はない）。

## B-050 [done|P3] `dumpDB` を段階ごとの関数に分ける
- 依存: B-021
- 概要: `dump.dumpDB` は、検査、古いファイルの削除、スキーマの書き出し、データの書き出しを 1 つの関数で行う。段階ごとの関数に分けて、読みやすく、テストしやすくする。B-021 で `Tables` が警告を返すようになった後に行う。
- 前提: 段階は `readSchema`（読み出しと、ライタが出せないものの警告）、`planFiles`（出力ファイル名の決定と確保）、スキーマファイルの書き出し、`writeTables`（データファイル）、`writeExtraFiles`（ルーチン・トリガー・イベント・制約）。ルーチン以下の 4 種類は `extraFiles` の一覧で、名前の確保と書き出しが共有する。挙動と出力は変えない。
- 受け入れ条件:
  - [x] `dumpDB` を段階ごとの関数に分ける
  - [x] 挙動と出力は変わらない（既存のテストが通る）
- 結果: `dumpDB` は段階を順に呼ぶだけになった。確保の順序（スキーマ、ルーチン、トリガー、イベント、制約、データ）と警告の順序は元のまま。`task check` と、MySQL 8.0 / 8.4 の `task test:integration` が通った。

## B-051 [done|P3] テスト用のグローバル変数を `Options` に置き換える
- 依存: B-049, B-050
- 概要: `dump.fileWriter` と `source.largeTableRows` はテストが書き換えるためのグローバル変数で、並列実行のテストを妨げる。`Options` のフィールドとして渡す形にする。B-049 と B-050 で触るファイルが変わった後に行う。
- 前提: `fileWriter` は `dump.Options.FileWriter`、`largeTableRows` は `source.Config.LargeTableRows`（0 は既定の 500000、負の値は鍵のない全テーブルで警告）にする。`t.Parallel()` は、この 2 つのグローバルを書き換えていたテストに付ける。MySQL 全体のグローバルリードロックを取るテスト（`reloadUser` を使う `TestJobsWriteFailureEndsEverySession` と `TestJobsCancelEndsEverySession`）は、他のテストの書き込みを止めるので並列にしない。
- 受け入れ条件:
  - [x] 2 つのグローバル変数がなくなり、`Options` のフィールドで渡す
  - [x] 該当するテストが `t.Parallel()` で動く
- 結果: `fileWriter` と `largeTableRows` は無くなった。`failOn` は `Options.FileWriter` に渡す関数を返し、`hookFileWriter` は削除した。`t.Parallel()` を、`internal/source` の 2 テストと `internal/dump` の 7 テストに付けた。`task check` と、MySQL 8.0 / 8.4 の `task test:integration` が通った。

## B-052 [done|P2] ロガーを標準の `log/slog` にする
- 概要: 今のログは `dump.Options.Log`（`io.Writer`）に `fmt.Fprintf` で書く警告だけで、レベルがない。`Options.Log` を `*slog.Logger` にし（nil なら出力を捨てる）、既存の警告（非 InnoDB、大きなテーブル）を `Warn` にして DB 名・テーブル名を属性で渡す。ログは標準エラー出力に出す（README の「エラーと警告は標準エラー出力」は維持する）。進捗ログは B-053 で足す。
- 前提: 警告の本文は変えず、`database` を属性で渡す（トリガーの警告は `table`・`trigger` も）。テーブル名は元の警告の本文に含まれる。`--log-level` / `--log-format` の不正な値は使い方のエラー。
- 受け入れ条件:
  - [x] `--log-level`（debug / info / warn / error、既定は info）と `--log-format`（text / json、既定は text）を追加する
  - [x] 既存の警告が `Warn` で出て、標準出力には何も出ない
  - [x] 既存の警告のテストを新しい形式に合わせて更新する
  - [x] README の使い方にフラグを追記する

## B-053 [done|P3] 進捗を `slog` で出力する
- 依存: B-052
- 概要: DB の開始と終了、テーブルごとの行数・バイト数・所要時間を `Info` で出す。パスワード、接続文字列、行の値はログに出さない。
- 前提: メッセージは `dumping database`（`database`）、`table dumped`（`database`、`table`、`rows`、`bytes`、`files`、`duration`）、`database dumped`（`database`、`tables`、`rows`、`bytes`、`files`、`duration`）。`bytes` と `files` はデータファイルだけを数える（スキーマ・ルーチン・トリガー・イベント・制約のファイルは含めない）。`table dumped` は書き終えた順に出る（`--jobs` が 2 以上だとテーブルの順と違う）。`database dumped` はファイルを仮の名前で書き終えた時点で、入れ替えの前に出る。失敗した DB には出ない。
- 受け入れ条件:
  - [x] DB とテーブルの進捗が `Info` で出る
  - [x] ログにパスワード・接続文字列・行の値が出ないことをテストで確認する
- 結果: `writeTable` が行数とデータファイルのバイト数を数えて `table dumped` を出し、`Run` が `dumping database` / `database dumped` を出す（`dbTotals` が DB ごとの集計で、B-091 の要約はこれを足し合わせる）。README に「Progress」節を足した。統合テスト `TestProgressLog`（`--jobs` 1 と 3）で、件数が実際のファイルの大きさと一致すること、`Debug` レベルのログにも行の値・パスワード・接続文字列が出ないことを確かめた。

## B-054 [done|P2] 動作確認用のサンプルデータを作る
- 概要: 手元で `mysqldance` を試したり、出力の差分を見たりするための、小さくて多様なサンプルデータを SQL ファイルで用意する。設計書 9 節のテスト方針にある形を網羅する: 改行・引用符・バックスラッシュ・NUL・日本語・絵文字を含む文字列、BLOB / VARBINARY / BIT、外部キー（循環参照を含む）、2 段のビュー、主キーなしのテーブル、生成列と `INVISIBLE` 列、非 ASCII の DB 名、複数 DB。追加のツールを増やさないよう、SQL ファイル（`scripts/sample/`）と `Taskfile.yml` のタスクだけで作る。値は固定にし（`NOW()` や `RAND()` を使わない）、何度作っても同じデータになる。
- 結果: `scripts/sample/` の SQL 3 本（`sample_main`、`sample_second`、`サンプル`）と、`Taskfile.yml` の `sample:up` / `sample:down` / `sample:verify`。8.0 と 8.4 で投入でき、2 回作ったダンプ 15 ファイルがバイト単位で一致することを `task sample:verify` で確かめた。
- 前提: 既定のバージョンは 8.4、既定のポートは 33071（統合テストの 33061〜33063 と重ならない）。コンテナ名は `mysqldance-sample`。SQL は `docker exec -i` の標準入力から流す（Docker デーモンが別ホストでも動く）。2 回作って一致を確かめる手順は `task sample:verify` として用意する。
- 受け入れ条件:
  - [x] `task sample:up` で Docker の MySQL（バージョンは `VERSION=8.0` / `8.4` で選べる）を起動してサンプルを投入し、`task sample:down` で片付ける
  - [x] 上に挙げた形がすべて入っている
  - [x] 同じ手順で 2 回作って `mysqldance` でダンプし、全ファイルがバイト単位で一致する（`task sample:verify`）
  - [x] README の「Development」に使い方を書く

## B-055 [done|P2] 性能測定用の大量データを作る
- 依存: B-054
- 概要: 行数を指定して大きなテーブルを作る。B-017（割り当て削減）、B-018（`ORDER BY` の影響）、B-044・B-045（ストリーム化）の測定に使う。サーバー側で生成する（`scripts/sample-big/big.sql`）ので、データを送る手間がなく速い。キーの種類（整数の主キー、文字列の主キー、キーなし）と、行の大きさ（短い行、BLOB を含む大きい行）を選べる。値は固定で、同じ指定なら同じデータになる。
- 結果: `task sample:big`（`ROWS`、`ROWSIZE=short|large|both`、`BLOB_BYTES`）が DB `sample_big` に 6 テーブル（`int_` / `str_` / `nokey_` × `short` / `large`）を作る。8.4 で 100 万行を測った: `short` のみ 17 秒（約 0.2 GB）、`both` は 264 秒（約 4.2 GB）。同じ指定で 2 回作り、`CHECKSUM TABLE` が一致することを確かめた。
- 前提: 既定の行数は 100000（誤って大きく作らない）、`BLOB_BYTES` は 1024、ポートは 33072、コンテナ名は `mysqldance-sample-big`（`sample:up` と同時に動かせる）。再帰 CTE は使わず、`seq` 表を倍々で作ってチャンク（1 万行）ごとに挿入する（トランザクションが行数に比例して大きくならない）。文字列の主キーは行番号の MD5（挿入順にならない）。コンテナの起動は `sample:up` と共通の内部タスク `sample:start` に切り出した。
- 受け入れ条件:
  - [x] `task sample:big ROWS=1000000` のように行数を指定して作れる
  - [x] 整数の主キー、文字列の主キー、キーなしの 3 種類のテーブルが作られる
  - [x] 100 万行を作る所要時間の目安を README に書く

## B-056 [done|P2] 複数 DB の指定を、出力に触る前にすべて検証する
- 概要: `--db a --db typo` や `--db a --db mysql` では、2 つ目の不備が 1 つ目の DB のファイルを書き換えた後に見つかり、出力先が中途半端になる。B-003 で全 DB が 1 つの接続になったので、`Use` で全 DB の存在とシステム DB でないことを先に確かめられる（B-003 のレビューで指摘。README の「Failure handling」の「Multiple databases」の挙動が変わる）。
- 結果: 調べると、README の「Failure handling」どおり、コミット前の失敗では最終パスのファイルは元から変わらなかった。残っていた不備は、2 つ目以降の DB の不備が 1 つ目の読み出しの後に見つかることと、出力先の作成と一時ファイルの掃除が検証より先に走ることだった。`source.Open` がロックを取る前に全 DB の存在とシステム DB でないことを確かめ、`dump.Run` は `Open` を出力先の準備より前に呼ぶようにした（`--jobs` 2 以上の経路も同じ）。テストは `TestBadDatabaseTouchesNothing` と `TestSameDatabasesTwiceSameChecksum`（`internal/dump`）。
- 受け入れ条件:
  - [x] 存在しない DB やシステム DB が 1 つでも含まれるとき、どの DB のファイルも削除・作成されない
  - [x] README の「Failure handling」を新しい挙動に合わせて更新する
  - [x] 同じ指定で 2 回作ったデータが一致する（行のチェックサムで確認する）

## B-057 [done|P2] FLUSH TABLES WITH READ LOCK の待ち時間に上限を設ける
- 概要: B-005 で非 InnoDB のテーブルがあるとき `FLUSH TABLES WITH READ LOCK` を取るようにしたが、実行中の長い文を待つ間、後続の文もすべて待たされ、待ちの上限がない（B-005 のレビューで指摘）。上限を設け、超えたらエラーで終了する。
- 確定した仕様: フラグは `--lock-timeout <duration>`（既定 `30s`、`0` は上限なし＝サーバーの `lock_wait_timeout` に従う）。ロック用の接続に `SET SESSION lock_wait_timeout` を設定してから `FLUSH TABLES WITH READ LOCK` を実行する（秒未満は切り上げ）。超えたらエラー 1205 を包み、`--lock-timeout` を延ばす・長い文の終了を待つ・`--no-lock` を挙げて終了する（再試行はしない）。`--no-lock` のときは使わない。
- 結果: `source.Config.LockTimeout`（`--lock-timeout`、既定 30s）を追加した。`lockGlobal` がロック用の接続に `lock_wait_timeout` を秒単位（切り上げ）で設定してから FTWRL を実行し、超えたら 1205 を包んだエラーで終了する。テストは `TestLockTimeout`（`--jobs` 1 と 2、`internal/source`）ほか。
- 受け入れ条件:
  - [x] ロック取得の待ち時間を指定するフラグ `--lock-timeout` を追加し、超えたらエラーにする（`--jobs` 1 と 2 以上の両方）
  - [x] 長いクエリが動いているサーバーで、上限内に失敗して他の文を巻き込み続けないことを統合テストで確かめる
  - [x] README に書く

## B-058 [done|P3] INSERT の区切りのハッシュを混ぜて、偶数の RowsPerInsert でも偏らないようにする
- 概要: `datafile.Write` の区切りは FNV-1a 32 ビットの生の値を `RowsPerInsert` で割った余りで決める。FNV-1a の下位ビットは入力の下位ビットにしか依存しないため、行が同じ末尾（`')` など）を持つと、偶数の値（50、100 など）で余りが 0 になる行が極端に少なくなりうる（B-009 で `--rows-per-file` の実装中に、末尾が共通のキーで 0 件になることを確認した。B-009 の `Split` はハッシュを混ぜて解決した）。その場合は `MaxInsertBytes` でしか区切られない。ただし、出力を変えると既存のダンプの差分が一度だけ大きく出る。
- 前提: `Split` と同じ `mix32`（MurmurHash3 の finalizer）を、`fileStream.add` の判定に使う。
- 受け入れ条件:
  - [x] `RowsPerInsert` が偶数のときも、区切りの間隔が平均 `RowsPerInsert` 行に近いことを、末尾が共通の行でテストする
  - [x] 出力が変わることを README に書く
- 結果: 区切りの判定を `mix32(h)%RowsPerInsert` にした。テストは、行のパリティが全行で同じ（修正前は全行で区切る、または 1 件も区切らない）行を、`RowsPerInsert` が 2〜128 の偶数で書いて、文の数が行数/N の 0.7〜1.3 倍に収まることを確かめる。README の「Determinism and ordering」に、初回のダンプだけ区切りが変わることを書いた。

## B-059 [done|P2] FLOAT と -0 を復元後も同じビットに戻るように出力する
- 概要: B-016 の検証で、`FLOAT` 列がダンプ → 復元でビット単位では戻らないこと、`FLOAT` / `DOUBLE` とも `-0` が `0` になることが分かった（8.0.x / 8.4.x の両方）。サーバーのテキストプロトコルは `FLOAT` を有効数字 6 桁で出すため、7〜9 桁が必要な値で下位ビットが落ちる（例: `3.4028235e38` → `3.40282e+38`、`16777216` → `1.67772e+07`）。`DOUBLE` のその他の値（サブノーマル数を含む）は一致した。詳細は設計書 11 節。出力の表記が変わると既存のダンプの差分が一度だけ大きく出る。
- 結果: 実機（8.0 / 8.4）で、`TestFloatDoubleRoundTrip` の `FLOAT` と `DOUBLE`（`-0` を含む 300 行）が skip なしでビット単位で一致した。表記が変わるのは、6 桁を超える桁が要る `FLOAT`、指数表記になる大きい / 小さい `FLOAT`、`-0`（`-0e0`）で、README の「Determinism and ordering」に書いた。同じテストは MySQL 5.7.44 と MariaDB 10.11 / 11.4 でも skip なしで通った。
- 確定した仕様（実機 8.4 で確認）:
  - `-0` が落ちる原因は出力のリテラル。サーバーは `-0` と出力するが、`-0` は整数 `0` の単項マイナスなので `0` になる。`-0e0` と書けば `-0` のまま入る。`FLOAT` / `DOUBLE` の値が `-0` のときは `-0e0` と出力する。
  - `FLOAT` は `SELECT` で `` `f` * 1e0 `` として読む（`CAST(f AS DOUBLE)` は 8.0.17 より前と 5.7 で使えない。`* 1e0` は `-0` を保ち、`FLOAT` の正確な値を `DOUBLE` で返す）。Go で `float32` にして最短表記（`strconv` の `'g'`、`-1`、32 ビット）にする。`0.1` は `0.1` のまま。`FLOAT` の範囲を超える表記（`3.4028235e38` はサーバーが範囲外として拒否する）になるときは、正確な `DOUBLE` の最短表記（`3.4028234663852886e38`）にする。
- 受け入れ条件:
  - [x] `FLOAT` の値と `-0` が、復元後にビット単位で元と一致する（`internal/dump` の `TestFloatDoubleRoundTrip` の `FLOAT` と `DOUBLE` が skip でなく通る。8.0 と 8.4。テストの既知の不一致の許容は外す）
  - [x] 6 桁以下で往復できる値と `DOUBLE` の出力は、できるだけ変えない（変わるなら README に書く）
  - [x] 出力の表記が変わることを README に書く（決定性は保つ）

## B-060 [done|P2] 統合テストの接続先ホストを環境変数で指定できるようにする
- 概要: `task test:integration` が MySQL に接続するホストは `HOST` 引数（既定 `127.0.0.1`）でしか変えられない。Docker デーモンが別の場所にある環境では `host.docker.internal` が要り、毎回引数を付けるか worktree ごとに設定が要る。環境変数 `MYSQLDANCE_TEST_HOST` でも指定できるようにし、ユーザー単位の設定（`~/.claude/settings.json` の `env` やシェルの profile）に置けば worktree を作り直しても引き継がれるようにする。既定値は変えない。
- 受け入れ条件:
  - [x] 優先順位は `HOST` 引数 > `MYSQLDANCE_TEST_HOST` > `127.0.0.1` にする
  - [x] `MYSQLDANCE_TEST_HOST` だけを指定して `task test:integration` が通る（8.0 と 8.4）
  - [x] Taskfile のコメントに環境変数と優先順位を書く

## B-061 [done|P3] `go install` でも `--version` が意味のある値を出すようにする
- 概要: `--version` の `version` / `commit` は ldflags でしか入らず、`go install ...@vX.Y.Z` や `go build` で作ったバイナリは `dev (commit unknown)` と出る。ldflags が空のときに限り、`runtime/debug.ReadBuildInfo()` の `Main.Version` と `vcs.revision` に切り替える。B-032 のレビューで指摘された。
- 前提: 値ごとに判断する（`version` が `dev` のときだけ `Main.Version` を、`commit` が `unknown` のときだけ `vcs.revision` を使う）。`Main.Version` が空か `(devel)` のときは既定値のまま。作業ツリーに変更があれば `vcs.modified` を見てコミットに `-dirty` を付ける。
- 受け入れ条件:
  - [x] ldflags を渡さずに `go build` したバイナリが、VCS の情報があればコミットを表示する
  - [x] ldflags を渡したビルドの表示は変わらない

## B-062 [done|P3] SQLite 向けの出力でビューを変換する
- 依存: B-036
- 概要: B-036 の SQLite 向け出力はビューを出力しない（警告のみ）。MySQL の `SHOW CREATE VIEW` は `ALGORITHM` / `DEFINER` / `SQL SECURITY` 句、文字コード指定子（`_utf8mb4'x'`）、`db`.`t` 形式の修飾名、SQLite にない関数（`IF()`、`CONCAT()`、`DATE_FORMAT()` など）を含むため、変換の範囲を決める（単純な `SELECT` だけを通して残りは警告する、など）。
- 前提（仕様確定）: `SHOW CREATE VIEW` の本文をトークン分割し、許可リスト方式で変換する。`ALGORITHM` / `DEFINER` / `SQL SECURITY` 句、同じ DB の `db`. 修飾、文字コード指定子を除く。列・JOIN・WHERE・GROUP BY・ORDER BY・LIMIT と許可した関数だけを通す。関数は MySQL と意味が同じものだけ許可する（`COUNT` / `SUM` / `MIN` / `MAX` / `AVG` / `COALESCE` / `IFNULL` / `NULLIF` / `ABS` / `ROUND` / `UPPER` / `LOWER` / `SUBSTR` / `TRIM` / `REPLACE` など）。`IF(a,b,c)` は `CASE WHEN`、`CONCAT(a,b)` は `(a || b)` に書き換える。それ以外（`DATE_FORMAT` など未知の関数、`WITH CHECK OPTION`、別 DB の参照など）は理由つきの警告にして出力しない。MySQL と意味が変わりうる式（`/`、文字列リテラルとの比較、`ORDER BY` の照合順序）を含むビューは出力するが、変換したビューごとに「結果が MySQL と異なりうる」と理由つきの警告を出す。README に書く。
- 結果: `internal/writer/sqliteview.go` に許可リスト方式の変換を足した。ビューは依存順にテーブルの後へ書く。出力しなかったビューや別 DB を読むビューを読むビューも出力しない（理由つきの警告）。`CONCAT` の引数は括弧で包み、`COUNT(DISTINCT a, b)` は出力しない。意味が変わりうる式を含むビューは出力して注意の警告を出す。列の型を使う警告は B-113。
- 受け入れ条件:
  - [x] 変換できるビューが SQLite にリストアでき、できないビューは理由つきの警告になる
  - [x] 意味が変わりうる式を含むビューは、出力したうえで注意の警告になる
  - [x] 出力は決定的である
  - [x] README の SQLite の節を、ビューの扱いに合わせて更新する

## B-063 [done|P3] SQLite 向けの出力で、外部キーの参照先が UNIQUE / 主キーでないときに警告する
- 依存: B-036
- 概要: InnoDB は、外部キーが参照する列に UNIQUE でない通常のインデックスがあれば足りるが、SQLite は参照先の列が主キーか UNIQUE インデックスであることを求める。B-036 の出力はこの外部キーをそのまま書くので、リストアは通る（`foreign_keys=OFF`）が、利用者が外部キーを有効にすると、子テーブルへの書き込みが `foreign key mismatch` で失敗する。B-036 のレビューで指摘された。
- 前提（仕様確定）: 参照先の列が、親テーブルの主キーまたは UNIQUE インデックスの列と（順序を問わず）一致しない外部キーは、出力せず、理由つきの警告にする（SQLite で外部キーを有効にしても子テーブルへ書き込めるようにするため）。SQLite 向けに出力しない索引（FULLTEXT / SPATIAL、式、生成列）は UNIQUE とみなさない。親テーブルを読んでいない場合は判定せず、そのまま出力する。README に書く。
- 結果: `internal/writer/sqlite.go` の `isSQLiteParentKey` で判定する。
- 受け入れ条件:
  - [x] 参照先の列が親テーブルの主キーでも UNIQUE インデックスでもない外部キーは、理由つきの警告になる（外部キーを出力するか落とすかは実装時に決める）
  - [x] 参照先が主キーまたは UNIQUE の外部キーの出力は変わらない

## B-064 [done|P3] PostgreSQL 向けの出力でビューを変換する
- 依存: B-035
- 概要: B-035 の PostgreSQL 向け出力はビューを出力しない（警告のみ）。MySQL の `SHOW CREATE VIEW` は `ALGORITHM` / `DEFINER` / `SQL SECURITY` 句、文字コード指定子、`db`.`t` 形式の修飾名、PostgreSQL にない関数（`IF()`、`CONCAT()` の挙動、`DATE_FORMAT()` など）を含むため、変換の範囲を決める（単純な `SELECT` だけを通して残りは警告する、など）。B-062（SQLite 向け）と方針を揃える。
- 仕様（確定）: B-062 と同じ許可リスト方式（`SHOW CREATE VIEW` の本文をトークン分割し、既知の語だけ通す）。識別子は `"` で囲み直し、`IF` は `CASE WHEN`、`IFNULL` は `COALESCE`、`CONCAT` は `||` に書き換える。PostgreSQL は `CREATE VIEW` の時点で型・`GROUP BY` を検査し、通らないとリストア全体が止まるため、確実に通らない形（boolean 列（`TINYINT(1)`）を整数と比べる式、主キー以外の非集約列を `SELECT` する `GROUP BY` など）は列定義とトークンから静的に検出し、理由つきの警告にして出力しない。別 DB を参照するビュー・出力しなかったビューを読むビューも出力しない。意味が変わりうる式（文字列の比較・並び順、整数の `/` など）を含むビューは、出力したうえで注意の警告を出す。
- 受け入れ条件:
  - [x] 変換できるビューが PostgreSQL にリストアでき、できないビューは理由つきの警告になる
  - [x] boolean 列の整数比較と非集約列の `GROUP BY` を含むビューは、出力せず理由つきの警告になる
  - [x] 実機の PostgreSQL（統合テスト）で、出力したビューが MySQL と同じ行を返す
  - [x] 出力は決定的である
  - [x] `README.md` の `--target postgres` の節と設計書を更新する

## B-065 [done|P3] PostgreSQL 向けの出力で、別の DB を参照する外部キーを出力する
- 依存: B-035
- 概要: B-035 の PostgreSQL 向け出力は、DB ごとの制約ファイル（`<db>.90-constraints.sql`）を後ろに置くため、別の DB（別のスキーマ）を参照する外部キーを警告して出力しない（`a.90-constraints.sql` は `b.00-schema.sql` より前に動く）。復元順を保ったまま出力する。
- 仕様:
  - 別の DB を参照する外部キーは、元の DB と参照先の DB のうち、**ファイル名の順（`LC_ALL=C` のバイト順）で後ろの DB** の `<db>.90-constraints.sql` に出す。後ろの DB の制約ファイルは、両方の DB のスキーマとデータの後に動くので、外部キーを追加できる。新しいファイルは足さない。
  - 参照先の DB が今回のダンプに含まれないときは、今のとおり警告して出力しない（理由は「ダンプしない DB を参照する」と分かる文言にする）。参照先の表や列が出力されない・一意キーでないなどの既存の理由も、今のとおり警告して出力しない。
  - 1 つの DB だけをダンプしたときと、別の DB を参照する外部キーが無いときは、出力が 1 バイトも変わらない。
  - 「どの DB の制約ファイルか」は、DB の読み出し順（`opt.DBs` の順）ではなく、ファイル名の順で決める。ダンプの結果が、DB の指定順で変わってはならない（決定性）。
  - 前提: `internal/writer/postgres.go` の `WriteConstraints(w, s Schema)` は 1 つの DB の `Schema` だけを受け取り、`fk.RefSchema != s.DB` で別の DB の外部キーを捨てている。別の DB の外部キーを書くには、他の DB のスキーマが要る。`internal/dump/dump.go` の `dumpDB` は DB ごとに制約ファイルを作っているので、全 DB を読み終えた後で制約ファイルを作る形に変える（または、別の DB の外部キーの情報を `Run` が集めて渡す）。
  - 前提: 別の DB を参照する外部キーの検査（参照先の表・列が出力される、一意キー）は、参照先の DB の `Schema` を使って行う。メモリには、外部キーの検査に要る定義だけを保持する（全行は持たない）。
- 受け入れ条件:
  - [x] 2 つの DB（`a` と `b`）のうち `a` から `b` へ、`b` から `a` へ外部キーがある構成を、PostgreSQL にリストアでき、外部キーが働く（統合テスト。失敗するテストを先に書く）
  - [x] DB の指定順（`a b` と `b a`）が違っても、出力が 1 バイトも変わらない
  - [x] 1 つの DB だけをダンプしたときの出力は変わらない
  - [x] 参照先の DB をダンプしないときは、警告して出力しない
  - [x] README の PostgreSQL の節の「foreign keys into another database」の記述を、新しい動作に合わせる

## B-066 [done|P2] 5.7 のゼロ日付の既定値を 8.x へ復元できるようにする
- 依存: B-040
- 概要: 5.7 で `explicit_defaults_for_timestamp=OFF`（5.7 の既定）のとき、`TIMESTAMP NOT NULL` の列は `SHOW CREATE TABLE` に `DEFAULT '0000-00-00 00:00:00'` と出る。`--target mysql` はこれをそのまま出すので、`NO_ZERO_DATE` を含む既定の `sql_mode` の 8.x では、復元時に `Invalid default value` で失敗しうる（B-040 のコードレビューで指摘。実機では未確認）。まず実機で確かめ、失敗するなら、出力する方法（復元ファイルの `sql_mode` 設定など）を決める。
- 結果: 実機（5.7.44 → 8.4）で確かめた。**失敗しない**。8.4 自身の `sql_mode` では `CREATE TABLE ... DEFAULT '0000-00-00 00:00:00'` は拒否されるが、各ファイルのヘッダーの `SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO'` がセッションの mode を置き換え、`NO_ZERO_DATE` と strict が外れるため復元できる。出力は変えない。回帰テスト `TestMySQL57ZeroDateDefault`（`internal/dump`、`test:integration:mysql57`）を追加した。ヘッダーを省いた復元（`CREATE TABLE` だけを流す）は 8.x で失敗する。
- 受け入れ条件:
  - [x] 5.7.44 の `TIMESTAMP NOT NULL`（`explicit_defaults_for_timestamp=OFF`）の出力を、8.4 に復元した結果が分かる（失敗するか、しないか）
  - [x] 失敗する場合、復元できる出力になる。5.7 から 5.7 への復元は変わらない（失敗しないため出力は変更なし。5.7 → 5.7 も同テストで確認）
  - [x] README の「MySQL 5.7」節を結果に合わせる

## B-067 [done|P2] README に互換性の表（読み出し元 × 出力形式 × 復元先）を書く
- 概要: 対応状況が README の冒頭、MariaDB 節、5.7 節、Limitations に散っていて、「どのサーバーのダンプをどの版に復元できるか」がどこにもまとまっていない。今ある知見だけで表を書く。コードは変えない。表は 2 つ: (1) 読み出し元（MySQL 5.7.44 / 8.0 / 8.4 / MariaDB 10.11 / 11.4。5.6 と 5.5 は未確認の行として入れ、B-079 と B-080 の結果で更新する）× `--target`（mysql / sqlite / postgres）、(2) 出力 × 復元先の版（MySQL 系の復元先、PostgreSQL 17、SQLite は `modernc.org/sqlite` 内蔵の版）。凡例は「テスト済み / 条件つき / 失敗を確認 / 未確認」の 4 段階にし、テストの裏が取れていないマスを「テスト済み」にしない。
- 結果: README の「Compatibility」節（冒頭の近く）に、凡例（Tested / Conditional / Fails / Unverified）と 2 つの表を書いた。表 2 は、`--target mysql` の出力 × MySQL 系の復元先の表と、`sqlite` / `postgres` の復元先（`modernc.org/sqlite` v1.62.0 は SQLite 3.54.1、`sqlite3` コマンド 3.46.1 / 3.8.2 / 3.7.9、PostgreSQL 14〜18）の表に分けた。
- 前提: 5.6 は B-079 で手動で確かめたが、本ツールが拒否する版なので「未確認」のままにした（B-095 の後に更新する）。MySQL 8.4 の出力を MariaDB に流すと失敗する件は、設計書 11 節（B-037）の記録に基づく。
- 受け入れ条件:
  - [x] 2 つの表と凡例が README の冒頭近くにあり、各サーバーの節からリンクされている
  - [x] 「テスト済み」のマスは、それを確かめるテストまたは設計書の記録に対応する（B-066 の件は「条件つき」にする）
  - [x] `CLAUDE.md` に「対応するサーバーや復元先が変わったら、README の表を同じ変更で更新する」を足す

## B-068 [done|P2] PostgreSQL の複数の版で統合テストを実行する
- 概要: `--target postgres` の統合テストは `postgres:17` だけで確かめている。現行のサポート版（14〜18）で実行できるようにし、通らない版があれば、原因と、出力の構文が要求する最低の版を記録する。直すかどうかは別項目にする。
- 前提: 出力の元は MySQL 8.4 だけにする（版の組み合わせを増やさない）。専用タスクは `-run Postgres` で `TestPostgres*` だけを実行する（`TESTFLAGS` で変えられる）。
- 結果: 14.24 / 15.19 / 16.15 / 17.11 / 18.6 のすべてで 6 つの統合テストが通った。通らない版はなく、README の変更は不要。詳細は設計書 11 節。
- 受け入れ条件:
  - [x] `Taskfile.yml` に PostgreSQL のイメージを選ぶ変数（`PG_IMAGE`）を足し、`task test:integration:postgres` で 14〜18 を順に実行できる（`task test:integration` の既定には含めない）
  - [x] 各版の結果（通る / 通らない、通らない場合は失敗したテストと原因）を設計書 11 節に記録する
  - [x] 通らない版があれば、その構文と最低の版を README の PostgreSQL 節に書く（通らない版が無かったので、書くものは無い）

## B-069 [done|P2] SQLite の復元を `sqlite3` コマンドで確かめる
- 概要: SQLite 向けの出力は `cat dir/*.sql | sqlite3` で復元する使い方を想定しているが、テストは Go 組み込みの `modernc.org/sqlite`（v1.62.0）で復元していて、実際の `sqlite3` コマンドは使っていない。コマンドでの復元を確かめ、出力が要求する最低の版を調べる。
- 前提: テストは README と同じ `LC_ALL=C cat dir/*.sql | sqlite3 db` の形で復元し、`modernc` の復元と同じ表・同じ問い合わせで値を比べる。`sqlite3` が `PATH` に無い環境では skip する。CI は `integration.yml` と同じく、ログに skip の文言が残ったら失敗にする（`ubuntu-latest` に `sqlite3` が入っている）。最低の版は、古い `sqlite3` を載せた Docker イメージで実機に流して確かめる。
- 結果: 手元と CI（`ubuntu-latest`）の `sqlite3` 3.46.1 で、MySQL 8.0 / 8.4 とも行数と値が一致した。最低の版は 3.7.16（実機で通ったのは 3.8.2 から。3.7.9 は失敗）。詳細は設計書 11 節。
- 受け入れ条件:
  - [x] `sqlite3` コマンドで出力を復元するテストを追加する（`sqlite3` が無い環境では skip し、CI では skip を失敗にするかを決めて書く）
  - [x] 手元と CI の `sqlite3` の版で、行数と値が一致する
  - [x] 出力が使う構文のうち、新しい版で入った機能と、その最低の版を設計書 11 節に記録する

## B-070 [done|P3] TiDB を読み出し元・復元先にできるか調べる
- 概要: TiDB は MySQL プロトコルと MySQL 8.0 の SQL に互換がある。TiDB を読み出し元にしたときと、`--target mysql` の出力の復元先にしたときの差異を実機で確かめて、設計書に記録する。コードは変えない。対応するかどうかの判断と実装は、結果を見てから別項目にする（B-037 の MariaDB、B-039 の 5.7 と同じ流れ）。
- 前提: 検証は Docker の `pingcap/tidb`（amd64 / arm64 のイメージがあることを確認済み。単体で起動する構成を使う）で行う。
- 受け入れ条件:
  - [x] 現行の安定版の TiDB で、`dialect` の全クエリの結果と `SHOW CREATE` の書式を MySQL 8.4 と比べる
  - [x] 現在のバイナリをつないだときの挙動（どこで失敗するか）を確かめる
  - [x] `START TRANSACTION WITH CONSISTENT SNAPSHOT` と `FLUSH TABLES WITH READ LOCK` の挙動を確かめる
  - [x] MySQL 8.4 の出力を TiDB に復元できるかを確かめる
  - [x] 結果と、対応する場合の方針を設計書 11 節に書く

## B-071 [done|P3] CockroachDB を `--target postgres` の復元先にできるか調べる
- 概要: CockroachDB は PostgreSQL のワイヤプロトコルと SQL に互換がある。本ツールは MySQL 系のサーバーしか読まないので、読み出し元にはならず、`--target postgres` の出力の復元先として確かめる。実機で復元を試し、通らない構文を設計書に記録する。コードは変えない。対応するかどうかの判断と実装は、結果を見てから別項目にする。
- 前提: 検証は Docker の `cockroachdb/cockroach`（amd64 / arm64 のイメージがあることを確認済み。単一ノードの非セキュア構成を使う）で行う。
- 受け入れ条件:
  - [x] 現行の安定版の CockroachDB に `--target postgres` の出力を復元し、通るか、通らない構文は何かを記録する
  - [x] 復元後の行数と値が、元の MySQL と一致するかを確かめる（通る範囲で）
  - [x] 結果と、対応する場合の方針を設計書 11 節に書く

## B-072 [done|P3] DuckDB に今の出力を復元できるか調べる
- 概要: DuckDB は SQL が PostgreSQL に近く、`duckdb < file.sql` で流せる。`--target postgres` と `--target sqlite` の既存の出力が、そのまま DuckDB に復元できるかを実機で確かめ、結果を設計書に書く。コードは変えない。通らない構文があれば記録し、専用の writer を足す価値があるかは、結果を見てから別項目にする。
- 仕様:
  - 前提: DuckDB は公式の Docker イメージがない。PyPI の `duckdb`（現行の安定版。版は着手時に確かめて設計書に書く）を `uv run --with duckdb` で使い、ファイルの DB に復元する（`duckdb` の CLI は使わず、Python の API で、出力ファイルを辞書順に 1 つずつ流す）。
  - 前提: 元の MySQL は 8.4。値の比較は、B-071（CockroachDB）と同じ表・同じ問い合わせにする（`task test:integration:postgres` の既存の統合テストを流用または参照する）。
  - 前提: 結果の記録先は設計書 11 節。コードとテストは変えない（調べるための一時スクリプトは、リポジトリに入れない）。
- 受け入れ条件:
  - [x] 現行の安定版の DuckDB に、`--target postgres` と `--target sqlite` の出力を復元して、通るか、通らない構文は何かを記録する
  - [x] 通る範囲で、復元後の行数と値が元の MySQL と一致するかを確かめる
  - [x] 結果と、対応する場合の方針（既存の出力を流用するか、writer を足すか）を設計書 11 節に書く

## B-073 [done|P3] ClickHouse 向けの出力に必要な対応を調べる
- 概要: ClickHouse は `CREATE TABLE` に `ENGINE` と `ORDER BY` が必須で、型は `Nullable(...)` で包み、外部キーや CHECK がなく、文字列のエスケープも MySQL と違う。MySQL からの型の対応、主キーから `MergeTree` の `ORDER BY` を決める規則（キーなしのテーブルは `tuple()` など）、文字列リテラル、1 レコード 1 行の `INSERT` の取り込みの速さを実機で確かめ、writer の方針案を設計書に書く。コードは変えない。writer の実装は、結果を見てから別項目にする。
- 前提: 検証は Docker の `clickhouse/clickhouse-server`（amd64 / arm64 のイメージがあることを確認済み）で行う。
- 仕様:
  - 前提: 設計書 11 節に書くのは、型の対応表、リテラルの書き方、主キー・キーなし・生成列の方針案、取り込みの所要時間（実行した環境と版つき）。コード、テスト、Taskfile は変えない。
  - 前提: 10 万行の取り込みは、MySQL 8.4 から本ツール（`--target mysql`）で出した 1 レコード 1 行の `INSERT` を、ClickHouse の構文に合わせて書き換えたもの（または同じ形の手書きの SQL）を、`clickhouse-client` で流して測る。書き換えの方法も記録する。
  - 前提: writer の方針案は「案」。実装するかどうかは、結果を見てから別項目にする。
- 受け入れ条件:
  - [x] 現行の安定版の ClickHouse に、手書きの `CREATE TABLE` と `INSERT` で、本ツールの型の対応表（`internal/writer` の postgres.go / sqlite.go を基にする）の全ての型を入れられるかを確かめる
  - [x] 文字列、バイナリ、`NULL`、日時、`DECIMAL` のリテラルの書き方と、復元後の値の一致を記録する
  - [x] 主キーのあるテーブル、ないテーブル、生成列の扱いの方針案を書く
  - [x] 1 レコード 1 行の `INSERT` を 10 万行取り込む所要時間を記録する

## B-074 [done|P3] StarRocks / Doris を読み出し元・復元先にできるか調べる
- 概要: StarRocks と Apache Doris は MySQL プロトコルを話す OLAP の DBMS で、TiDB（B-070）と同じく、読み出し元にも `--target mysql` の出力の復元先にもなりえる。差異を実機で確かめて設計書に記録する。コードは変えない。対応するかどうかは、結果を見てから別項目にする。
- 仕様:
  - 前提: 検証は Docker の `starrocks/allin1-ubuntu` と `apache/doris`（どちらも amd64 / arm64 のイメージがあることを確認済み）で、単体で起動する構成を使う。Doris は all-in-one 相当のタグを着手時に探す（FE と BE の 2 コンテナ構成でもよい）。どちらも、使った版を設計書に書く。
  - 前提: 進め方と記録の形は B-070（TiDB。`rg -n -A 12 '^## B-070 ' docs/backlog-done.md` と設計書 11 節の該当項）に合わせる。`START TRANSACTION WITH CONSISTENT SNAPSHOT` と `FLUSH TABLES WITH READ LOCK` の挙動も、B-070 と同じく確かめて記録する。
  - 前提: 片方が、環境（メモリなど）の都合で起動できなければ、できた側だけ記録し、できなかった理由を書く。その場合も項目は `done` にしてよいが、未確認の側を設計書に明記する。
  - 前提: コード、テスト、Taskfile は変えない。
- 受け入れ条件:
  - [x] StarRocks と Doris のそれぞれで、現在のバイナリをつないだときの挙動（どこで失敗するか）と、`dialect` の全クエリの結果を MySQL 8.4 と比べる
  - [x] MySQL 8.4 の出力を、それぞれに復元できるかを確かめる（`CREATE TABLE` に必要な `DISTRIBUTED BY` などの扱いを含む）
  - [x] 結果と、対応する場合の方針を設計書 11 節に書く

## B-075 [done|P3] ファイル形式（CSV / JSON Lines / Parquet）の出力を設計する
- 概要: OLAP の DBMS では、1 レコード 1 行の `INSERT` より、CSV や Parquet のほうが取り込みが速く自然なことがある。本ツールの不変条件（決定性、差分の局所性、黙って落とさない）をファイル形式でも守れるか、出力の形（テーブルごとのファイル、スキーマの置き場所、`NULL` と空文字、バイナリ、日時、型の情報）を調べて、設計書に方針を書く。コードは変えない。形式ごとの実装は、結果を見てから別項目にする。
- 仕様:
  - 前提: 設計書の新しい節（既存の最後の節の次の番号）に書く。11 節には書かない（調査の記録ではなく、設計の案のため）。
  - 前提: 決定性は、同じデータから 2 回書いて `diff` で一致することを、実機（Parquet は Python の `pyarrow` か `duckdb`、`uv run --with` で）で確かめて書く。確かめていない形式は「未確認」と書く。
  - 前提: 差分の局所性は、行を 1 つ変えたときの `git diff` の大きさで評価する。Parquet は、行グループの区切りを行の内容で決められるかも調べる。
  - 前提: 出力を実装するかどうかは決めない。優先順位は「案」として書く。
- 受け入れ条件:
  - [x] CSV、JSON Lines、Parquet のそれぞれで、決定的な出力にするための条件を調べて書く（例: Parquet は書き出しの設定と作成日時などのメタデータを固定する）
  - [x] Git で差分を見られるかを形式ごとに評価する（Parquet はバイナリなので、差分の局所性を満たせるか）
  - [x] `NULL` と空文字、バイナリ、日時、`DECIMAL`、`BIT` を、形式ごとに欠落なく表せるか確かめ、表せないものを記録する
  - [x] 型の情報（スキーマ）を出力のどこに置くかの案を、形式ごとに書く
  - [x] 実装する形式の優先順位と、`--target` で選ぶのか別のフラグにするのかの案を書く

## B-076 [done|P3] libSQL / Cloudflare D1 に SQLite 向けの出力を復元できるか調べる
- 概要: libSQL（Turso）と Cloudflare D1 は SQLite の SQL を受ける。`--target sqlite` の既存の出力が、そのまま復元できるかを確かめ、結果を設計書に書く。コードは変えない。通らない構文があれば記録し、対応するかどうかは結果を見てから別項目にする。B-069（`sqlite3` コマンドでの復元）と合わせて、SQLite 系の復元先の表（B-067）を埋める。
- 前提: libSQL の検証は Docker の `ghcr.io/tursodatabase/libsql-server`（amd64 / arm64 のイメージがあることを確認済み）で行う。D1 は Cloudflare のサービスで、コンテナでは再現できない。ローカルで動かす `wrangler` の D1（`wrangler d1 execute --local`）で確かめ、実サービスは未確認と書く。
- 仕様:
  - 前提: `wrangler` は `pnpm dlx wrangler`（版は着手時に確かめて設計書に書く）で使う。リポジトリに依存を足さない。
  - 前提: libSQL のサーバーへは HTTP（`sqld` の `/v2/pipeline`）か、`libsql` のクライアントで流す。どちらを使ったかを記録する。出力ファイルは辞書順に 1 つずつ流す。
  - 前提: 元の MySQL は 8.4。値の比較の表・問い合わせは、B-069 の `sqlite3` コマンドでの復元と同じにする。
  - 前提: コード、テスト、Taskfile は変えない。
- 受け入れ条件:
  - [x] libSQL のサーバーに `--target sqlite` の出力を復元して、通るか、通らない構文は何かを記録する
  - [x] 通る範囲で、復元後の行数と値が元の MySQL と一致するかを確かめる
  - [x] D1 は、ローカルの `wrangler` で同じ確認をした結果と、確認していない範囲（実サービスの制限）を設計書 11 節に書く

## B-077 [done|P3] 互換 DBMS の検証用コンテナを起動するタスクを作る
- 概要: B-070（TiDB）、B-071（CockroachDB）、B-073（ClickHouse）、B-076（libSQL）、B-074（StarRocks / Doris）の調査は、それぞれ別の DBMS のコンテナを手で起動して確かめることになる。起動と待機、後始末を `Taskfile.yml` のタスクにまとめ、`task compat:up NAME=tidb` のように使えるようにする。統合テストの既定（`task test:integration`）には含めない。対象は、イメージの存在と起動方法が調査で確かめられたものから足す。
- 仕様:
  - 前提: `Taskfile.yml` の `test:integration:one` の作り（`PORT` / `HOST` / `TIMEOUT` の変数、`docker run`、TCP の待機、後始末）に合わせる。変数名は `test:integration` と同じにする。
  - 前提: この項目で足す対象は、起動方法が設計書 11 節に記録済みの TiDB（`pingcap/tidb:v8.5.7`。タグを固定する）と CockroachDB（`cockroachdb/cockroach`、`start-single-node --insecure`）。ClickHouse と libSQL は、B-073 / B-076 で起動方法が分かった時点で足せるので、その時点で未完なら、足せたものだけで PR にし、残りは別項目に積む（`NAME` に未対応の名前を渡したら、対応する名前の一覧を出して失敗する）。
  - 前提: コンテナ名は `mysqldance-compat-<NAME>`、ホストのポートは `NAME` ごとの既定値（`PORT` で上書きできる）。既存の `mysqldance-test` と衝突しない。
  - 前提: 起動方法を変える場合に備え、タグは `Taskfile.yml` の 1 か所の変数にまとめる。
- 受け入れ条件:
  - [x] TiDB と CockroachDB を、`NAME` で選んで起動し、接続できるまで待つタスクがある（ClickHouse と libSQL は、起動方法が分かっていれば足す。未対応の `NAME` は、対応する名前の一覧を出して失敗する）
  - [x] 後始末のタスクがあり、`PORT` と `HOST` は `test:integration` と同じ変数で上書きできる（Docker デーモンが別のホストにある場合を含む）
  - [x] 各 DBMS の接続方法（DSN とクライアント）と、起動に必要な環境変数を README の Development 節に書く

## B-078 [done|P2] 読み出し元の互換性を検査し、推奨オプションを示す機能を設計する
- 概要: 接続先のサーバーを検査して、「このサーバーはこのオプションで読める」「この設定は要注意」と報告する機能（例: `mysqldance check` のようなサブコマンド）の案を設計書に書く。読み出し元は本ツールが接続して調べられるので、利用者が問題に気づく前に示せる。復元先はこのツールが接続しないので、同じことは難しい。代わりに、読み出したデータと選んだ `--target` の組み合わせで復元できない値（PostgreSQL に入らないゼロ日付や NUL など）を、読み出し元の検査として前もって示す案を含める。古い版（5.6 以前。B-079 から B-082）で分かったこと（ゼロ日付、`latin1` に入った UTF-8、TLS の下限）も検査の対象に入れる。コードは変えない。実装は、案を見てから別項目にする。
- 受け入れ条件:
  - [x] 検査する項目の一覧を作り、各項目について「何を調べるか」「見つかったときの推奨オプションまたは対処」を書く。少なくとも次を含める: 版と方言の判定、`RELOAD` 権限と `--no-lock`、`SHOW VIEW` 権限、全列への `SELECT` 権限、非 InnoDB のテーブル、対応しない `TABLE_TYPE`、TLS の可否と `--ssl-mode`（5.7 の暗号スイートの件を含む）、`show_create_table_verbosity` のグローバル設定、`explicit_defaults_for_timestamp` とゼロ日付、`lower_case_table_names`、`--target` ごとに入らない値
  - [x] 出力の形（人が読む表と、機械が読める形式）と、終了コードの案を書く
  - [x] 検査が読み取りだけで、サーバーの状態を変えないことを保証する方法を書く（ロックを取らない、など）
  - [x] 既存のダンプの失敗やエラーメッセージと重複する部分を整理し、検査とダンプで判定のコードを共有する案を書く
  - [x] 復元先の検査を本ツールで扱わない理由と、代わりに README の互換性の表（B-067）で示す範囲を書く
- 結果: 設計書 13 節に案を書いた。`mysqldance check` サブコマンド、16 の検査項目（C01 から C16）、表と JSON Lines の出力、終了コード（0 / 1 / 2）、読み取りだけの保証（許可する文の限定、`READ ONLY` のトランザクション、文の記録、`Com_%` カウンタ）、ダンプと判定を共有する方式、復元先を検査しない理由を決めた。実機（8.4、5.7.44、5.6.51、MariaDB 10.11）で、権限の読み方（ロール経由は `SHOW GRANTS`）、`FLUSH_TABLES` だけで FTWRL が通ること、変数の有無、値の検出の問い合わせを確かめた。別件は B-104。

## B-079 [done|P2] MySQL 5.6 と 5.7 の差異を調べる
- 概要: 古い MySQL を新しい MySQL や MariaDB に移したい利用者のために、読み出し元の下限を下げる第一歩として、5.6 の挙動を実機で確かめる（B-037 の MariaDB、B-039 の 5.7 と同じ流れ）。`dialect` の全クエリの結果と `SHOW CREATE` を 5.7 と並べて比べ、現在のバイナリが 5.6 のどこで失敗するかを確かめる。コードは変えない。対応は、結果を見てから別項目にする。
- 前提: 検証は Docker の `mysql:5.6`（公式イメージ。amd64 のみなので、5.7 と同じく `--platform linux/amd64` で起動する）で行う。
- 受け入れ条件:
  - [x] 現在のバイナリを 5.6 につないだときの挙動（拒否、`SET` の失敗、クエリの失敗のうち、どこで止まるか）を記録する
  - [x] `dialect` の全クエリが 5.6 で動くか、列の形が 5.7 と同じかを確かめる。動かないものと、代替を書く
  - [x] `SHOW CREATE` の書式の差、ゼロ日付、小数秒（5.6.4 以降）、TLS の可否（本ツールの下限は TLS 1.2）を記録する
  - [x] 5.6 の出力（`--target mysql`）を、新しい 8.4 と MariaDB に復元できるかを確かめる
  - [x] 結果と、対応する場合の方針を設計書 11 節に書く
- 結果: 設計書 11 節に記録した。5.6.51 は、拒否を外すだけで 5.7 向けの `dialect`（`mysql57`）のままダンプでき、`dialect` の全クエリの結果と `--target mysql` の出力が 5.7.44 と一致した。出力は新しい 8.4・MariaDB 10.11・11.4 に復元できた。5.6 だけの注意は TLS（公式イメージは無効。証明書を設定すれば TLS 1.2 でつながる）とゼロ日付。対応は B-095。

## B-080 [done|P3] MySQL 5.5 と 5.6 の差異を調べる
- 依存: B-079
- 概要: B-079 に続き、5.5 の挙動を実機で確かめる。5.5.3 より前は `utf8mb4` がなく、`SET NAMES utf8mb4` が使えない。5.5 の中の版（5.5.3 以降と、それより前）で何が変わるかを確かめる。コードは変えない。5.1 以前は公式イメージがなく、需要が見えてから別項目にする。
- 仕様:
  - 前提: 依存の B-079 は `done`（設計書 11 節に 5.6.51 の記録がある）。比べる相手は、その記録の 5.6.51 と 5.7.44 の結果。
  - 前提: 5.5 は `--platform linux/amd64` で起動する。TLS は、B-079 と同じく、公式イメージの状態（有効か）を確かめて書く。
  - 前提: 検証は Docker の `mysql:5.5`（公式イメージ。amd64 のみ）で行う。5.5.3 より前の版は公式イメージにあるか確かめ、なければ「未確認」と書く。
  - 前提: コード、テスト、Taskfile は変えない。記録は設計書 11 節の、5.6 の項の次に書く。
- 受け入れ条件:
  - [x] 現在のバイナリを 5.5 につないだときの挙動を記録する
  - [x] `dialect` の全クエリと `SHOW CREATE` の書式を 5.6 と比べる
  - [x] `SET NAMES utf8mb4` が使えない版の扱いの方針案（`utf8` で読む、など）を書く
  - [x] 5.5 の出力を、新しい 8.4 と MariaDB に復元できるかを確かめる
  - [x] 結果を設計書 11 節に書く
- 結果: 設計書 11 節に記録した。5.5.62 は、拒否を外すだけで 5.7 向けの `dialect`（`mysql57`）のままダンプでき、`dialect` の全クエリの結果は 5.6.51 と同じで、`--target mysql` / `sqlite` / `postgres` の出力は 5.7.44 と（挿入時刻を除いて）バイト単位で一致し、新しい 8.4 と MariaDB 10.11 / 11.4 に復元できた。5.5 だけの注意は、TLS 1.0 までしか話せず本ツールでは `--ssl-mode disabled` でしかつなげないこと（B-082 に渡す）と、`START TRANSACTION READ ONLY` がないこと（B-078 の検査に影響する）。5.5.3 より前は、公式イメージがなく未確認（5.5.40 が最も古いタグ）。方針案は設計書に書いた。実装は B-158 に積んだ。

## B-081 [done|P2] `latin1` の列に入った UTF-8 の扱いを設計する
- 概要: 古いシステムでは、`latin1` の列に UTF-8 のバイト列をそのまま入れているものがある。本ツールは `SET NAMES utf8mb4` で読むので、`latin1` として変換し、二重エンコードの文字化けにしてしまう。列の実体が UTF-8 のときに、バイト列を変えずに移す方法と、利用者に選ばせる方法（フラグ、列の指定、検出と推奨）を設計書に書く。版を問わず効くので、古い版への対応（B-079、B-080）とは独立に進められる。コードは変えない。
- 受け入れ条件:
  - [x] `latin1` の列に UTF-8 のバイト列を入れたテーブルを、現在のバイナリでダンプして復元すると、どう壊れるかを実機で再現して記録する（8.4 で確かめる）
  - [x] バイト列を保つ読み方（`SET NAMES binary` で読む、`CONVERT` を使う、など）を実機で確かめ、復元先で正しい文字になる条件を書く
  - [x] 実体が UTF-8 か `latin1` かを、データから検出できる範囲を調べる（検出して推奨するか、利用者に指定させるかの案を書く）
  - [x] 決定性と差分の局所性を保てるか、`--target sqlite` / `postgres` ではどう表すかを書く
- 結果: 設計書 14 節に案を書いた（8.4.13 で確認。5.7 / 5.6 / MariaDB は未確認）。今の既定の出力は、`latin1` の列のまま復元する限りバイト単位で正しい（255 バイトの往復でも一致）。壊れるのは `utf8mb4` へ移す、SQLite / PostgreSQL へ移す、ファイルを読む場合。UTF-8 の文字列を `latin1` の列に（非厳格な `sql_mode` で）入れると `???` に静かに化けるので、値を直すなら列の宣言も `utf8mb4` にする。案は、既定は変えず、オプトインの `--latin1-as-utf8 DB.TABLE.COLUMN`（`CAST(col AS BINARY)` で読み、不正な UTF-8 はエラー）。検出は `check` の C12 の集計問い合わせ（4 分類）で、ダンプは自動で切り替えない。別件は B-105。

## B-082 [done|P3] TLS の下限を下げるオプションを設計する
- 概要: 本ツールの TLS は 1.2 以上が下限で、TLS 1.1 までのサーバー（古い MySQL。5.7.21 で確認済み）には `--ssl-mode disabled`（平文）でしか接続できない。暗号化したまま古いサーバーに接続できる選択肢（`--tls-min-version` のようなフラグ）が要るか、要るならセキュリティ上の注意をどう示すかを設計書に書く。`GODEBUG` で RSA 鍵交換を戻す方法（5.7.44 で確認済み）との関係も整理する。コードは変えない。
- 仕様:
  - 前提: 今の下限は `internal/source/tls.go` の `MinVersion: tls.VersionTLS12`（4 か所）。設計書 11 節の B-079 の記録のとおり、5.6.51 は証明書を設定すれば TLS 1.2 でつながるので、下限を下げる必要があるのは 5.7.21 以前（TLS 1.1 まで）と 5.5 の一部。
  - 前提: 「5.5 のサーバーで確かめる」は、B-080 の記録（5.5 の TLS の状態）があればそれを使う。B-080 が未完なら、自分で `mysql:5.5` を起動して確かめ、確かめた範囲を書く。
  - 前提: Go の `crypto/tls` が TLS 1.0 / 1.1 を許す条件（`MinVersion` と `GODEBUG` の `tls10server` など）は、リポジトリの `go.mod` の Go の版で、実際に接続して確かめる。
  - 前提: コード、テスト、Taskfile は変えない。記録は設計書の 11 節の TLS の項に近いところか、新しい節に書く。
- 受け入れ条件:
  - [x] Go の標準ライブラリで、TLS 1.0 / 1.1 と古い暗号スイートで接続するために必要な設定を調べ、5.6 と 5.5 のサーバーで接続できるかを実機で確かめる
  - [x] フラグの案（名前、既定値、`--ssl-mode` との関係）と、README に書く警告を書く
  - [x] 平文（`--ssl-mode disabled`）と比べた利点と、下限を下げることのリスクを書く
- 結果: 設計書 18 節に案を書いた（Go 1.26.0 で、5.5.62 / 5.6.51 / 5.7.21 / 5.7.44 に実機でつないで確認）。5.5.62 は TLS 1.0、5.7.21 は TLS 1.1 までで、どちらも `AES256-SHA`（RSA 鍵交換）を選ぶ。**版を下げるだけでは通らず、RSA 鍵交換のスイートを足す必要がある**（どちらも `unexpected EOF`）。`MinVersion` と `CipherSuites` をコードで明示すれば、`GODEBUG` なしで通る。5.7.44 は版を下げずスイートだけで通り、5.6.51 は何も変えずに通る。案は、独立した 2 つのフラグ `--tls-min-version`（既定 1.2）と `--tls-legacy-ciphers`（既定は偽）で、TLS を使うモードでだけ指定でき、警告を README・`slog.Warn`・エラーのヒントで出す。全量のダンプと `verify-ca` の上での確認はしていない。実装は B-159 に積んだ。

## B-083 [done|P2] ダンプの差分の要約を出す機能を設計する
- 概要: 出力は 1 レコード 1 行で、`INSERT` は行の内容で区切るので、前回の出力との差を行の単位で数えられる。ダンプの終了時に「3 ファイルが変更、`orders` に +120 / −5 行、`users` は変更なし」のような要約を出す機能の案を設計書に書く。git に依存しない。コードは変えない。実装は、案を見てから別項目にする。
- 受け入れ条件:
  - [x] 要約の内容（ファイルの追加・削除・変更、テーブルごとの追加・削除の行数、変更なしの扱い）と、出力の形（人が読む形と、機械が読める形）の案を書く
  - [x] 比べる相手（書き換える前の出力ディレクトリ）の読み方と、大きなテーブルで時間とメモリを増やさない方法を書く
  - [x] 要約を出すフラグの名前と既定（既定で出すか、`--summary` のように明示するか）の案を書く
  - [x] 失敗したときに、前のダンプが残る（README の「Failure handling」）ことと矛盾しないかを確かめる
- 前提: 既定は出さず `--summary` を付けたときだけ出す。人が読む形は標準出力（ログは標準エラー出力）、機械が読める形は `--summary-format json`（JSON Lines）。終了コードは変えない。
- 結果: 設計書 15 節に案を書いた。単位（`schema` / `data`（部品をつないで 1 つ）/ `triggers` / `constraints`）と状態（added / removed / changed / unchanged）、更新は −1 +1 と数えること、行末の `,` と `;` を除いて行を比べること（模擬で、除かないと +2 −3、除くと本来の +2 −2）、前回のファイルを commit の前に読み取りだけで、窓つきの先頭からの同時走査（メモリはテーブルの大きさによらない。窓を超えたら `exact: false`）で比べること、比較の失敗は commit の前の失敗として扱い、要約は commit が成功してから出すこと（Failure handling と矛盾しない）、を決めた。巨大テーブルでの実測は未確認（15.8）。コードは変えていない。

## B-084 [done|P3] git との連携（commit と履歴の整理）を設計する
- 概要: 出力ディレクトリを git で管理する使い方を勧めているので、ダンプの成功後に commit する、履歴を整理して容量を節約する、といった機能を、ツールに入れるべきかを設計書に書く。履歴の書き換えは取り返しがつかないので、ツールに入れずに README の手順にする案も比べる。個人情報の削除要請のとき、過去のダンプに残るデータを消す手順も扱う。コードは変えない。B-083（差分の要約）はコミットメッセージの材料になるが、依存はしない。
- 仕様:
  - 前提: 記録先は設計書（`docs/superpowers/specs/2026-11-09-mysqldance-design.md`）の末尾の新しい節（17 節）。コードは変えない。
  - 前提: `git` は実機（`/usr/bin/git`）で試す。試験用のリポジトリは作業ディレクトリの外（スクラッチか `/tmp`）に作り、このリポジトリの履歴には触らない。容量と手順の比較には、`task` のサンプルデータ（B-054）のダンプを数回重ねたものを使う。
  - 前提: 結論は「ツールに入れるもの」と「README の手順にとどめるもの」の 2 つに分ける。ツールに入れるものの実装は別の項目として積まず、結論に「積むならこの項目」と書くだけにする（B-103 と同じ扱い）。
  - 前提: B-083（差分の要約。完了済み）はコミットメッセージの材料として触れるだけで、依存しない。
- 受け入れ条件:
  - [x] `--commit` のような、成功したときだけ commit する機能の案を書く（外部の `git` コマンドを呼ぶか、ライブラリを使うか。作業ツリーが汚れているとき、フックと認証、利用者の git の設定との関係、コミットメッセージの作り方）
  - [x] 履歴の整理（`git gc`、部分クローン、古い履歴を新しいブランチに切り直す運用、浅いクローン）の方法を実機で試し、容量と手順を比べる。ツールに入れる場合の安全策（確認の必須化など）も書く
  - [x] 個人情報の削除要請に応じて、過去のダンプからデータを消す手順を調べて書く
  - [x] ツールに入れるものと、README の手順にとどめるものの方針を書く
- 結果: 設計書 17 節に案を書いた（git 2.47.3、MySQL 8.4、約 90 万行・32 MiB のダンプを 12 回 commit して確認。コードは変えていない）。ツールに入れるのは `--commit` と `--commit-message` だけ（外部の `git`、書いたファイルと消したファイルだけを stage、ダンプの前にリポジトリの外・`.gitignore`・detached HEAD・rebase の途中・未 commit の変更を検査、`--no-verify` なし、push しない）。README の手順にとどめるのは `git gc`、浅い・部分クローン、履歴の切り直し、個人情報の削除、push。実機の結果: `gc` なしだと 156.70 MiB、`git gc` で 12.19 MiB、`--aggressive` で 10.08 MiB（1 回分のダンプだけの履歴は 10.02 MiB で、変更が 0.1% 未満の履歴は容量の問題にならない）。ファイルが少なく大きいので `git gc --auto` は動かず、`git gc` を手で行う必要がある。個人情報の削除は、`filter-branch` で行を消す（`INSERT` の最後の行を消すときは前の行の `,` を `;` に直す）だけでは足りず、`refs/original`、reflog、`gc --prune=now`、リモートの強制 push とサーバー側の `gc`、ほかのクローンの作り直しまで要る（全 12 リビジョンで 0 件になったのは、ここまでやった後だけ）。実装は積まない（この項目の指示）。高い変更の割合、`git filter-repo`、実際のホスティング、go-git は未確認（17.9）。

## B-085 [done|P3] アーカイブと圧縮の出力を設計する
- 概要: 出力を tar や zip にまとめる、ファイルごとに gzip する（`*.sql.gz`。MySQL の公式イメージは `docker-entrypoint-initdb.d` の `*.sql.gz` をそのまま実行する）といった出力の案を設計書に書く。最大の論点は決定性（同じデータならバイト単位で一致）で、圧縮の出力が Go のバージョンで変わりうることも含めて、満たせる条件を調べる。git 管理には展開した SQL のままが向き、圧縮やアーカイブは転送と保管向けである、という切り分けを前提にする。B-075（ファイル形式の出力）の結果を見ながら進める。コードは変えない。
- 仕様:
  - 前提: 記録先は設計書（`docs/superpowers/specs/2026-11-09-mysqldance-design.md`）の末尾の新しい節（B-084 と同時に進めるときは続きの節番号）。コードは変えない。B-075 の結果は設計書 16 節にある。
  - 前提: 決定性の実験は、Go の標準ライブラリ（`archive/tar`、`compress/gzip`、`archive/zip`）で書いた使い捨てのプログラムを、リポジトリの外（スクラッチ）で動かす。このリポジトリに依存やコードを足さない。
  - 前提: Go の版の比較は、`go.mod` の版と、Docker の `golang:<別の版>`（古い版と新しい版の 2 つ）で同じ入力から作った gzip と zip のバイト列を比べて行う。
  - 前提: 復元は Docker の `mysql:8.4` と `mariadb`（`task test:integration:mariadb` が使う版のどちらか 1 つ）で確かめる。
- 受け入れ条件:
  - [x] tar（順序、更新日時、権限、所有者を固定）、ファイルごとの gzip、zip のそれぞれで、決定的な出力にする条件を調べ、同じバイナリで 2 回作ったときに一致するかを実機で確かめる
  - [x] Go のバージョンを変えたときに、gzip と zip の出力が変わるかを調べて記録する（変わるなら、決定性の保証は同じバイナリの範囲に限ると書く）
  - [x] `docker-entrypoint-initdb.d` に `*.sql.gz` を置いて復元できることを、MySQL 8.4 と MariaDB で確かめる
  - [x] 出力がディレクトリでなくなったときの、古いファイルの削除と失敗時の扱い（README の「Failure handling」）の整理と、フラグの案を書く
- 結果: 設計書 19 節に案を書いた（Go 1.21.13 / 1.26.0 / 1.27.1、MySQL 8.4.13、MariaDB 10.11.19。コードは変えていない）。同じバイナリで 2 回作った tar・ファイルごとの gzip・zip は、固定する項目を固定すれば一致する。**Go 1.27.1 で `compress/flate` の出力が変わった**（gzip は `NoCompression` でも、zip の `Deflate` も。1.21.13 と 1.26.0 は同じ。tar と zip の `Store` は版をまたいで同じ）ので、圧縮したバイト列の保証は同じ Go の版の範囲とし、展開した内容の一致を不変条件にする案。`*.sql.gz` は MySQL 8.4 と MariaDB 10.11 の `initdb.d` で復元でき、`CHECKSUM TABLE` が元と一致した。tar と zip は復元に使えず、**MariaDB のイメージは `*.tar.gz` を物理バックアップの復元として扱って失敗した**。Git の増分は、展開した `.sql` が 1 KiB、`.sql.gz` が 221 KiB、`.tar` が 0 KiB、`.tar.gz` が 211 KiB。現状の `IsOwned` は `.sql` だけを見るので、`--compress` の切り替えで古いファイルが残る。フラグは `--compress gzip` と `--archive tar`（`.tar.gz` と zip は最初は積まない）。アーカイブは commit が `rename` 1 回になり、今のディレクトリの出力より強い保証になるが、一時ファイルの掃除とロックはアーカイブごとに分ける必要がある。実装は B-160（`--compress gzip`）と B-161（`--archive tar`）。zstd・xz、長い名前の tar、途切れた `.sql.gz` の復元、大きいデータは未確認（19.10）。

## B-086 [done|P3] 復元用ファイルにクライアントコマンドを通さないサンドボックスを足す
- 概要: B-046 のトリガーと B-047 のルーチンと B-048 のイベントのファイルは、本体のテキストを生のまま書く（同じ出力経路 `writeDelimited` なので、対処は全部に効かせる。B-048 のセキュリティ指摘も同じ内容）。`mysql` クライアントには `DELIMITER` のほかに `\!`（シェル実行）などのコマンドがあり、細工した本体（コメントの中など）が復元時にクライアントのコマンドとして動く恐れがある（B-046 のセキュリティ指摘。実クライアントでは未確認）。B-046 では `DELIMITER` で始まる行だけをエラーにした。最近の mysqldump が出す先頭行 `/*!999999\- enable the sandbox mode */` を全ファイルのヘッダーに足すか、他の方法を取るかを、実クライアント（8.0 / 8.4）で確かめて決める。B-047 のセキュリティ指摘からの案も比べる: `NO_BACKSLASH_ESCAPES` の `sql_mode` の本体に `\` があるものを拒否する、本体を `PREPARE` + 16 進リテラルで流す、`mysql --system-command=OFF` などの復元側の設定を README で求める。
- 仕様:
  - 前提（質問の答え）: 実クライアントで動くと分かったら、`/*!999999\- enable the sandbox mode */` の先頭行（またはクライアントで確かめた別の方法）を、本体を生で書く 3 種類（トリガー・ルーチン・イベントのファイル。`writeDelimited` の経路）にだけ足す。テーブル・ビュー・データのファイルの出力は 1 バイトも変えない。動かないと分かったら何も変えず、結果を設計書 11 節に残すだけにする。
  - 前提: 検証は Docker の `mysql:8.0` / `mysql:8.4` の `mysql` クライアントで、細工した本体（コメントの中・文字列の中・通常の文の継続行の `\!` など）を持つ 3 種類のファイルを流して行う。`\!` が動いたかは、シェルで作るファイルの有無で確かめる。
  - 前提: 古いサーバーとクライアント（5.7、MariaDB）への影響は、`task test:integration:mysql57` と `task test:integration:mariadb` の復元で確かめる（先頭行が `/*!999999\- ... */` のコメントとして読み飛ばされること）。
  - 前提: 出力形式を変えるときは、`README.md` の該当節（トリガー・ルーチン・イベント）を同じ変更で更新する。
- 結果: 先頭行は `mysql` 8.0 / 8.4 / 5.7.44 のクライアントで効かず（`Unknown command '\-'`）、足さなかった（出力は変えていない）。`\!` は本体の行の途中と継続行の行頭で動き、コメント・文字列の中では動かない。設計書 11 節。
- 受け入れ条件:
  - [x] 細工した本体（コメントや文字列の中のクライアントコマンド）が、実クライアントで復元時に動くかを確かめ、結果を書く
  - [x] 動くなら、トリガー・ルーチン・イベントのファイルの先頭にだけ防ぐ行を足し（他のファイルの出力は変わらない）、README の出力の節を合わせる。5.7 と MariaDB でも復元できる

## B-087 [done|P2] 最終エラーを `slog.Error` で出す
- 依存: B-052
- 概要: 失敗時のエラーだけ `main.go` が `fmt.Fprintf` で標準エラーに書くので、`--log-format json` でも素のテキストが混ざり、`--log-level` も効かない。`dump.Run` が返したエラーを `Error` で出す。メッセージ本文は変えず、終了コードも変えない。使い方のエラー（フラグの不正）は従来どおり usage を出す。
- 受け入れ条件:
  - [x] `dump.Run` の失敗が `Error` で出る（text / json）
  - [x] 失敗時に標準出力には何も出ず、終了コードは 1 のまま
  - [x] README の使い方に、エラーも `--log-format` に従うと書く

## B-088 [done|P2] 接続・スナップショット・ロックの方式をログに出す
- 依存: B-052
- 概要: 起動後に何が起きているか分からない。接続先（host と port か socket。パスワードは出さない）、一貫性の取り方（`FLUSH TABLES WITH READ LOCK` を取ったか、InnoDB のみの一貫性スナップショットか）、`--jobs` で開いた接続数、ロックの取得待ちと保持の時間を `Info` で出す。詳細（実行した文の種類など）は `Debug`。
- 結果: `source.Config.Log`（`dump.Run` が `Options.Log` を渡す）に、`connected`（接続先、`jobs`、`connections`）、`global read lock acquired`（`duration` は待ち時間）、`consistent snapshot started`（`global_lock`）、`global read lock released`（`duration` は保持時間）を `Info` で出す。`Debug` は `FLUSH TABLES WITH READ LOCK`、`START TRANSACTION WITH CONSISTENT SNAPSHOT`、`UNLOCK TABLES`。README に「How the snapshot is made」節を足した。
- 前提: ロックの取得待ちと保持の時間は、どちらも属性 `duration` で渡す（メッセージで区別する）。ロックを取らないときは `acquired` / `released` を出さない。
- 受け入れ条件:
  - [x] 上の項目が `Info` で出て、パスワードと接続文字列は出ない
  - [x] ロックを取った場合と取らない場合の両方をテストで確認する（統合テスト）
  - [x] 時間は属性（`duration`）で渡し、出力ファイルの内容には影響しない

## B-089 [done|P3] 削除したファイルをログに出す
- 依存: B-052
- 概要: `removeStale` は前回のダンプのファイルを、`sweepTemps` は前回の一時ファイルを、何も言わずに消す。ユーザーのディレクトリのファイルを消す操作なので、消したファイル名を `Info`（`removeStale`）と `Debug`（`sweepTemps`）で出す。
- 結果: `removeStale` は `removed a file of an earlier dump`（`database`、`file`）を `Info` で、`sweepTemps` は `removed a temporary file of an earlier run`（`file`）を `Debug` で、削除した後に 1 件ずつ出す。どちらも `opt.Log` を引数で受ける。README の「Progress」の表に足した。
- 仕様:
  - 前提: 対象は `internal/dump/dump.go` の `removeStale`（`Info`）と `sweepTemps`（`Debug`）。`removeStale` は DB ごとなので `file` と `database` の属性を付け、`sweepTemps` は出力ディレクトリ全体を扱うので `file` だけを付ける。
  - 前提: `file` の値は、出力ディレクトリからの相対名（出力は平らなので、ファイル名そのもの）。ログの出力先は `opt.Log`（nil なら捨てる）で、`removeStale` と `sweepTemps` にロガーを渡す。
  - 前提: 削除の順序は今のまま（決定性のため、ログの順序もファイル名の順）。
- 受け入れ条件:
  - [x] 削除したファイルごとに 1 行出る（`removeStale` は `file` と `database`、`sweepTemps` は `file` だけ）
  - [x] 削除がない実行では何も出ない
  - [x] 出力ファイルの内容と失敗時のファイル扱いは変わらない

## B-090 [done|P3] 警告に `table` 属性を付ける
- 依存: B-052
- 概要: writer の警告は文字列（`Schema.Warn func(msg string)`）で渡り、テーブル名は本文に埋まっている。`--log-format json` でテーブルを絞り込めない。警告を構造（メッセージ、テーブル名）で渡し、`dump` が `table` 属性を付ける。メッセージ本文は変えない。
- 結果: `source.Warning{Table, Message}` を足し、`writer.Warning` はその alias。`Schema.Warn` は `func(Warning)`、`source.Tables` と `ExcludedRefs` は `[]Warning` を返す。`dump` の `logWarning` が、`Table` が空でないときだけ `table` 属性を付ける。ビューの警告（`view ... reads database ...`、`view ... is not output`、`view ... reads table ..., which is excluded`）は `Table` が空で、属性を付けない。外部キーの警告は、そのキーを持つテーブルを `Table` に持つ。README の「Warnings」節と除外の節に書いた。
- 仕様:
  - 前提: `writer.Schema.Warn`（`internal/writer/writer.go:48`）の型を、文字列から `writer.Warning{Table, Message string}` を受ける関数に変える。テーブルに紐づかない警告は `Table` を空にし、`dump` は空のときは `table` 属性を付けない。`database` 属性は今のまま `dump` が付ける（`dump.go:342`）。
  - 前提: `source.Tables` の警告（`dump.go:281` と `288` の経路）も、テーブル名を持つ形で返し、`dump` が `table` 属性を付ける。
  - 前提: テストは `Warn` を直接代入している（`internal/writer/*_test.go`）ので、型の変更に合わせて直す。
- 受け入れ条件:
  - [x] writer の警告のうちテーブルに紐づくものに `table` 属性が付く
  - [x] メッセージ本文と警告の順序（決定性）は変わらない
  - [x] `source.Tables` の警告にも `table` 属性が付く

## B-091 [done|P3] 完了時の要約を `Info` で出す
- 依存: B-053
- 概要: 全 DB の書き出しとファイルの入れ替えが終わった時点で、DB 数・テーブル数・行数・ファイル数・所要時間を 1 行の `Info` で出す。件数は B-053 の進捗の集計を使う。
- 結果: `Run` が、全 DB の書き出し・ファイルの入れ替え・`removeStale` が終わった後に、`dump finished`（`databases`、`tables`、`rows`、`bytes`、`files`、`duration`）を `Info` で 1 回だけ出す。件数は DB ごとの `dbTotals` の合計（`dbTotals.add`）で、`bytes` と `files` はデータファイルだけ。`duration` はロック取得の直後からの時間。失敗した実行では出ない（DB が 0 件の実行は `Run` が先にエラーにする）。README の「Progress」の表と説明に足した。統合テスト `TestProgressLogSummary`（2 DB の件数が実際のファイルと一致）、`TestProgressLogSummaryAfterRemoval`（削除の記録より後に出る）、`TestProgressLogNotDoneOnFailure`（失敗時に出ない）で確かめた。
- 仕様:
  - 前提: B-053 の `dbTotals`（`dump.go:165` の `database dumped` の元）を全 DB で足し合わせる。メッセージは `dump finished`、属性は `databases`、`tables`、`rows`、`bytes`、`files`、`duration`。`bytes` と `files` は B-053 と同じくデータファイルだけを数える。
  - 前提: 出すのは、全 DB の書き出しとファイルの入れ替え（`removeStale` を含む）が終わった後の 1 回だけ。失敗した実行と、DB が 0 件の実行は出さない。`duration` は実行全体（ロック取得から）の時間。
  - 前提: `README.md` の「Progress」節にメッセージを足す。
- 受け入れ条件:
  - [x] 成功時に要約が 1 行出る。失敗時には出ない
  - [x] 件数が実際の出力と一致することをテストで確認する

## B-092 [done|P3] PostgreSQL 向けの出力で `-0` と `FLOAT` が復元後も同じビットに戻るか確かめる
- 概要: B-059 は MySQL への復元だけを直した。`-0` が落ちる原因は、MySQL では bare な `-0` が整数 `0` の符号反転になることだった。`--target postgres` の `real` / `double precision` の列も同じ問題を持つ可能性がある（`internal/sqlvalue/postgres.go` の `PGNumber`。未確認）。`FLOAT` は B-059 で正確な最短表記になったので、`real` に戻るかも確かめる。確かめて、戻らなければ直す。調査で直す内容が決まる小さな項目なので、1 つの PR にする。
- 結果: PostgreSQL 17 で確かめたところ、`-0`（`FLOAT` も `DOUBLE` も）だけが `+0` に戻り、`FLOAT` の最大値・サブノーマル数を含む他の値は一致した。`-0e0` も `numeric` の `0` の符号反転なので直らず、引用符つきの `'-0'` と出すようにした（`sqlvalue.PGFloat` を新設し、`internal/writer/postgres.go` の `FLOAT` / `DOUBLE` をこの種類にした。MySQL と SQLite 向けの出力は変わらない）。統合テスト `TestPostgresFloatDoubleRoundTrip` が `float4send` / `float8send` でビット単位に比べる。結果は設計書 11 節、表記は README の「Determinism and ordering」に書いた。
- 仕様:
  - 前提: 比較は PostgreSQL 17 で、`float4send` / `float8send` のバイト列（`-0` と通常の 0 も区別できる）で行う。値は `FLOAT` / `DOUBLE` の最大値・最小の正規化数・サブノーマル数・`-0` を含める。テストは `task test:integration`（PostgreSQL 17 を含む）に入れる。
  - 前提: 直す場合は `internal/sqlvalue/postgres.go` の `PGNumber` だけを変え、MySQL 向けの出力は変えない。
- 受け入れ条件:
  - [x] PostgreSQL 17 で、`FLOAT` / `DOUBLE`（`-0`、`FLOAT` の最大値、サブノーマル数を含む）がダンプ → 復元で一致するかを、ビット単位で確かめる
  - [x] 一致しない値があれば、`-0` を `-0e0` 相当の形にするなど、一致する出力にする
  - [x] 結果を設計書 11 節に書き、出力の表記が変わるなら README に書く

## B-093 [done|P3] SQLite 向けの出力で `-0` と `FLOAT` が復元後も同じビットに戻るか確かめる
- 概要: B-092 の SQLite 版。SQLite の `REAL` は 8 バイトの `double` で、`FLOAT` の値も `double` として保存される。bare な `-0` は整数 `0` になり、`-0.0` は `REAL` の `-0` になる（未確認）。`internal/sqlvalue/sqlite.go` の数値のリテラルを確かめる。
- 結果: `-0` だけが `+0` に戻り、それ以外（`FLOAT` / `DOUBLE` の最大値・最小の正規化数・サブノーマル数を含む）は一致した。`-0` は、`REAL` 親和性の列が整数値の `double` を整数として保存して符号を失うため、リテラルを変えても直せない。列の型は変えず、SQLite 向けの行の書き出しが `-0` の個数を列ごとに数えて、表の最後に警告を 1 件ずつ出すことにした（`writer.Warner`、`sqliteRowWriter`、`sqlvalue.Value.IsNegativeZero`）。統合テスト `TestSQLiteFloatDoubleRoundTrip` が、ビット単位の比較と警告を確かめる。結果は設計書 11 節、警告は README に書いた。
- 仕様:
  - 前提: 比較は `/usr/bin/sqlite3` で行う。`-0` は `1.0/x`（`-Inf` になるか）と `typeof(x)` で見分ける。値は B-092 と同じ（`FLOAT` / `DOUBLE` の最大値・最小の正規化数・サブノーマル数・`-0`）。
  - 前提: 直す場合は `internal/sqlvalue/sqlite.go` だけを変え、他のターゲットの出力は変えない。
- 受け入れ条件:
  - [x] `sqlite3` で、`FLOAT` / `DOUBLE`（`-0` を含む）がダンプ → 復元で一致するかを、ビット単位で確かめる
  - [x] 一致しない値があれば、一致する出力にする（直せないので、警告を出す形にした。ユーザーの判断）
  - [x] 結果を設計書 11 節に書き、出力の表記が変わるなら README に書く

## B-094 [done|P2] `TestLockTimeout/jobs=2` が CI で間欠的に失敗するのを直す
- 概要: B-069 の PR（#43）の CI で、MySQL 8.0 の `TestLockTimeout/jobs=2`（`internal/source/lock_test.go`）が `lock_test.go:114: Open succeeded although the lock could not be taken within the timeout` で失敗した。同じコードの 1 回目の run は 8.0 / 8.4 とも通り、2 回目は 8.4 が通って 8.0 だけが失敗した。6 秒の `SLEEP` の文と 1 秒の `--lock-timeout` を、時間で競わせる作りが原因と推測している（未確認）。原因を調べ、再現させてから、安定させる。
- 結果: 原因はテストの作りで、実装（`lockGlobal`）は正しい。元の失敗は手元では再現できず（修正前に 8.0 / 8.4 で `-count=20` ずつ）、読みで特定した。別の失敗を 8.4 の `jobs=2` で 1 回再現した（`1 session(s) of ... are left on the server after the failed Open`）。(1) `Open` 失敗時の `sdb.Close` はクライアントのソケットを閉じるだけで、サーバーのセッション削除は非同期なのに、直後に `PROCESSLIST` を数えていた。(2) `waitFor` は `PROCESSLIST` に行が出れば進むが、その時点では文がテーブルを開いておらず、読み取りを止めない `FLUSH TABLES WITH READ LOCK` が先に取れて `Open` が成功しうる（元の失敗はこれと、6 秒対 1 秒の固定の競争と推測。再現はしていない）。直し方: 長い文を `SELECT id, SLEEP(60)` にして `KILL QUERY` で止め、`STATE = 'User sleep'` を待ってから `Open` し、残りセッションは期限つきでポーリングする。20 回の実行は 245 秒から 47 秒に縮んだ。
- 受け入れ条件:
  - [x] 失敗の原因を、再現するか、ログと `lock_test.go` の読みで特定する（テストの作りか、`FLUSH TABLES WITH READ LOCK` の取得の実装か）
  - [x] 原因がテストの作りなら、時間への依存を減らして直す。実装なら、失敗するテストを先に書いて直す
  - [x] `TestLockTimeout` を `-count=20` で、8.0 と 8.4 の両方で繰り返して全て通る

## B-095 [done|P2] MySQL 5.6 に対応する
- 依存: B-079
- 概要: B-079 の調査結果（設計書 11 節）に基づき、`dialectFor` の「5.7 以上が必要」の拒否を 5.6 まで緩め、5.6 は 5.7 向けの `dialect`（`mysql57`）をそのまま使う。`dialect` の中身は変えない。確認した版は 5.6.51 だけ。5.5 以前は対象外のまま拒否する（B-080 の結果を見てから別項目にする）。TLS の下限を下げる件は B-082。
- 前提: テストは `mysql:5.6`（5.6.51）。イメージは amd64 のみなので `--platform linux/amd64` で起動する。公式イメージの 5.6 は TLS 無効で起動する（証明書を自動生成しない）ので、既定の統合テストは `--ssl-mode` を `disabled` か `preferred`（平文に落ちる）で動かす。専用タスクは `test:integration:mysql56`。復元先は 8.4 と MariaDB 10.11 の 2 つで、タスクを 2 回に分けて走らせる（1 回目は全テストを 8.4 へ、2 回目は 5.6 の往復テストだけを MariaDB へ）。`--ssl-mode` は既定（`preferred`）のまま、平文で動かす（5.6 は TLS 1.2 を持つが、イメージは無効なので `disabled` にはしない）。
- 結果: `dialectFor` が `5.6.` を `mysql57` にした（`dialect` の中身は変えていない）。5.5 以前は `MySQL 5.6 or later (or MariaDB) is required` で拒否する。`task test:integration:mysql56` を足した（8.4 への 1 回目は全テスト、MariaDB 10.11 への 2 回目は `-run MySQL56`）。5.6 にない機能（JSON、生成列、同じイベントの複数トリガー）を使うテストの fixture は 5.6 で skip するか 5.6 向けにし、ユーザー名は 16 文字に収めた。往復テストは `TestMySQL56RoundTrip`。README に「MySQL 5.6」節と互換性の表の行を足した。5.7.44 の統合テストで落ちる `TestTriggers` / `TestTriggersRoundTrip` は、`origin/main` でも落ちる既存の失敗で、B-106 に積んだ。
- 受け入れ条件:
  - [x] `dialectFor` が 5.6 を `mysql57` にし、5.5 以前は拒否のまま。拒否のメッセージを「MySQL 5.6 or later」にする。`dialect` 以外のコードにバージョン固有の分岐を入れない
  - [x] 5.6.51 の実機で統合テストが通る（`task test:integration:mysql57` と同じ形の専用タスクで実行し、`task test:integration` の既定には含めない。MySQL 8 固有のテキストを前提にするテストは、テスト専用の判定で skip する）
  - [x] 5.6 の出力（`--target mysql`）を新しい 8.4 と MariaDB に復元して、行数と値が一致する往復テストがある（ゼロ日付、`DATETIME(3)` / `TIMESTAMP(6)`、暗黙の `TIMESTAMP` の既定値を含む）
  - [x] README の対象バージョンと、5.6 の注意（確認した版が 5.6.51 だけであること、TLS を有効にしないと `--ssl-mode preferred` が平文になること、ゼロ日付は `--target postgres` で失敗すること）を更新する

## B-096 [done|P2] PostgreSQL 向けの出力で、長すぎるインデックス名を決定的に短縮する
- 概要: `--target postgres` はインデックスと主キー制約を `<table>__<index>` と名付けるため、MySQL では有効な名前（テーブル名・インデックス名とも最大 64 文字）でも、PostgreSQL の上限（63 バイト）を超えて `pgIdent` でエラーになる。63 バイトを超えるときだけ、名前を決定的に短縮して出力を続ける。テーブル名・列名など、インデックス以外の名前が長すぎる場合は今まで通りエラー（対象外）。
- 方針: 超えたときだけ、`<table>__<index>` の先頭を UTF-8 の文字境界で切り、末尾に元の完全な名前（`<table>__<index>`）の短いハッシュ（固定長の 16 進）を付けて 63 バイト以内にする。名前が上限以内なら変えない（既存の出力は 1 バイトも変わらない）。時刻・乱数・マップの反復順は使わない。短縮した名前が他の名前と衝突したら、今まで通りエラーにする。
- 前提: ハッシュは元の完全な名前の SHA-256 の先頭 8 桁（16 進、小文字）で、`_` で区切って付ける（付ける部分は 9 バイト、先頭は最大 54 バイト）。
- 結果: `internal/writer/postgres.go` の `pgShortName` が、63 バイトを超える `<table>__<index>` を「先頭（文字境界で切る）+ `_` + 元の名前の SHA-256 の先頭 8 桁」に短縮する。主キー制約と通常・UNIQUE のインデックスに適用し、警告に元の名前と短縮後の名前を出す。短縮後の名前が他の名前と衝突したときは、元の名前を含むメッセージでエラーにする（失敗時は警告が出ないため）。テーブル名・列名・DB 名はこれまで通りエラー。統合テストは `TestPostgresLongIndexNames`（PostgreSQL 14〜18、MySQL 8.4）。README の PostgreSQL の節を更新した。
- 受け入れ条件:
  - [x] 63 バイトを超える `<table>__<index>` が、63 バイト以内の決定的な名前になる（同じ入力で複数回実行しても同じ。切り口が UTF-8 の途中にならない。マルチバイトの名前のテストを含む）。上限以内の名前は変わらない
  - [x] 主キー制約（`<table>__PRIMARY`）と通常・UNIQUE のインデックスの両方に適用される。短縮したときは、元の名前と短縮後の名前を警告に出す
  - [x] 短縮前の名前が違うのに、短縮後が同じになる場合（先頭が同じで長い名前の 2 つ）はハッシュで区別でき、他のテーブル・インデックスの名前と衝突するときだけエラーになる
  - [x] 実機の PostgreSQL で、長い名前のインデックスを持つテーブルを復元でき、`pg_indexes` で短縮後の名前が確認できる統合テストがある
  - [x] README の PostgreSQL の節（名前が 63 バイトを超えるとエラーになるという記述）を、インデックス名は短縮、それ以外はエラーに更新する

## B-097 [done|P2] PostgreSQL 向けの出力で、長すぎる外部キー制約名を決定的に短縮する
- 依存: B-096
- 概要: `--target postgres` は外部キー制約名（`fk.Name`、`internal/writer/postgres.go` の `pgIdent("foreign key", ...)`）が 63 バイトを超えるとエラーにする。MySQL の制約名は最大 64 文字なので、MySQL では有効な名前で失敗する。B-096 で作る短縮の関数をそのまま使い、制約名を短縮して出力を続ける。
- 方針: B-096 と同じ規則（超えたときだけ、文字境界で切って完全な名前のハッシュを付ける。上限以内は不変）。制約名は PostgreSQL ではテーブル単位でユニークなので、衝突の判定はテーブルの中で行う。
- 前提（実装時に確定）: 短縮と警告は、実際に出力する外部キーだけが対象（スキップする外部キーは今まで通り警告なしで名前を見ない）。衝突の判定は、同じテーブルの他の外部キーと、そのテーブルの主キー制約名（`<table>__PRIMARY` を B-096 の規則で短縮した名前）との間で行う。主キー以外の制約名は `pg_constraint` に入らない（UNIQUE は `CREATE UNIQUE INDEX` で作る）ので対象外。エラーには、短縮前の名前を含める（失敗した実行は警告を出さないため）。
- 結果: `internal/writer/postgres.go` の `WriteConstraints` が、出力する外部キーの名前を `pgShortName`（B-096 と同じ規則）で短縮し、警告に元の名前と短縮後の名前を出す。同じテーブルの他の外部キーと主キー制約名（`<table>__PRIMARY`）との衝突だけをエラーにし、エラーには短縮前の名前を含める。スキップする外部キーは名前を見ない。統合テストは `TestPostgresLongForeignKeyName`（MySQL 8.0 / 8.4、PostgreSQL 17）。README の PostgreSQL の節を更新した。
- 受け入れ条件:
  - [x] 63 バイトを超える外部キー制約名が、B-096 と同じ関数で決定的に短縮され、上限以内の名前は変わらない。短縮したときは、元の名前と短縮後の名前を警告に出す
  - [x] 同じテーブル内で短縮後の名前が衝突するときだけエラーになる
  - [x] 実機の PostgreSQL で、長い名前の外部キーを持つテーブルを復元でき、`pg_constraint` で短縮後の名前が確認できる統合テストがある
  - [x] README の PostgreSQL の節を更新する

## B-098 [done|P3] PostgreSQL 向けの出力で、長すぎるテーブル名を決定的に短縮する
- 依存: B-096
- 概要: テーブル名が 63 バイトを超える（MySQL は 64 文字までで、マルチバイトなら簡単に超える）と `--target postgres` はエラーにする。B-096 の短縮を使い、SQL の中のテーブル名だけを短縮する。出力のファイル名は MySQL の名前から作るので変わらない。
- 仕様:
  - 前提: 短縮は `internal/writer/postgres.go` の `pgShortName`（B-096）で、エラーにしている所は `pgIdent`。テーブル名は `pgIdent` の呼び出し元で `pgShortName` に置き換える。
  - 前提: 警告は `Schema.Warn`（B-090 が先に入っていれば `Warning{Table}` で）で、短縮したテーブルごとに 1 件。本文は元の名前と短縮後の名前を含み、決定的（同じ入力で同じ文字列、テーブル名の順）。
  - 前提: 出力ファイル名は MySQL の名前から作る（`internal/naming`）ので、このフラグ・規則とは独立。
- 受け入れ条件:
  - [x] 63 バイトを超えるテーブル名が B-096 と同じ規則で短縮される。`CREATE TABLE`、`INSERT`、外部キーの参照先、`<table>__<index>` の元になる名前のすべてで同じ短縮後の名前を使う（インデックス名は、短縮後ではなく元のテーブル名から作って B-096 の規則で短縮する）
  - [x] 短縮後の名前が、別のテーブル名（元から短い名前を含む）と衝突するときだけエラーになる。短縮したときは警告を出す
  - [x] 実機の PostgreSQL で、長い名前のテーブルをデータと外部キーごと復元できる統合テストがある
  - [x] README を更新する

## B-099 [done|P3] PostgreSQL 向けの出力で、長すぎる列名を決定的に短縮する
- 依存: B-096
- 概要: 列名が 63 バイトを超えると `--target postgres` はエラーにする。B-096 の短縮を使い、SQL の中の列名だけを短縮する。
- 仕様:
  - 前提: 短縮は B-098 と同じく `pgShortName`。列名の `pgIdent` の呼び出し元を置き換え、列名を出す全ての箇所（`CREATE TABLE`、データファイルの列リスト、インデックス、外部キー、生成列の式の中の参照があれば）で同じ関数を通す。
  - 前提: 警告はテーブルごとではなく列ごとに 1 件（テーブルの順、列の順）。
- 受け入れ条件:
  - [x] 63 バイトを超える列名が B-096 と同じ規則で短縮される。`CREATE TABLE`、データファイルの列リスト（生成列・`INVISIBLE` 列があって列名を出す表）、インデックス、外部キーのすべてで同じ名前を使う
  - [x] 同じテーブル内で短縮後の列名が衝突するときだけエラーになる。短縮したときは警告を出す
  - [x] 実機の PostgreSQL で、長い列名を持つテーブルをデータ・インデックス・外部キーごと復元できる統合テストがある
  - [x] README を更新する

## B-100 [done|P3] PostgreSQL 向けの出力で、`pg_` で始まる DB 名のスキーマ名を指定できるようにする
- 概要: MySQL の DB 名 1 つを同名の PostgreSQL スキーマにするため、`pg_` で始まる DB 名は予約名なのでエラーになり、救う方法がない。`--pg-schema DB=SCHEMA` を足し、その DB だけスキーマ名を変えられるようにする（繰り返し指定できる）。自動で名前を変える方式は、衝突と決定性の判断が増えるので採らない。
- 仕様:
  - 前提: フラグは `cmd/mysqldance/main.go` で `DB=SCHEMA` を繰り返し受け、`dump.Options` から PostgreSQL ライタに渡す。`SCHEMA` は PostgreSQL の識別子として 63 バイト以内であること（超えたら使い方のエラー）。
  - 前提: 今の `pg_` の判定の場所（`internal/writer/postgres.go`）で、指定があればそのスキーマ名を使い、無ければ今のエラーに `--pg-schema` の案内を足す。
- 受け入れ条件:
  - [x] `--pg-schema DB=SCHEMA` で、DB `DB` のスキーマ名が `SCHEMA` になる（`CREATE SCHEMA`、`search_path`、外部キー、ファイルの中身のすべて）。出力のファイル名は DB 名のまま変えない
  - [x] `--target postgres` 以外での指定、指定していない DB の指定、スキーマ名の重複、`pg_` で始まる指定先はエラーにする。指定が無い `pg_` の DB は、エラーのメッセージで `--pg-schema` を案内する
  - [x] 実機の PostgreSQL で、`pg_` で始まる DB を指定したスキーマ名で復元できる統合テストがある
  - [x] README のフラグの表と PostgreSQL の節を更新する

## B-101 [done|P2] 255 バイトを超える出力ファイル名を決定的に短縮する
- 概要: エスケープ後のファイル名が 255 バイトを超えると全ターゲットで実行が失敗する（`maxFileNameBytes`、`internal/dump/dump.go`）。非 ASCII の名前は 1 文字約 9 バイトに膨らむので、30 文字ほどの日本語のテーブル名で超える。超えたときだけ名前を短縮して続ける。
- 方針: 超えたときだけ、エスケープ後の DB 名・テーブル名のうち長い方の先頭を `%XX` の途中で切らずに切り、元のエスケープ済みの名前のハッシュ（固定長の 16 進）を付けて 255 バイト以内にする。上限以内の名前は変えない。ファイルの中身（SQL の中の名前）は変えない。
- 前提（実装時に確定）: DB 部分は DB 単位で 1 つに決める（DB のどれかのファイルが上限を超え、そのファイルで DB 部分が表部分以上に長いか、表部分を短縮する余地が無いとき、100 バイトに短縮する）。ファイルごとに決めると、同じ DB のファイルが別の接頭辞になり、辞書順が崩れるため。表部分は、DB 部分を決めた後で、残りに収まるよう短縮する（分割した表のパート番号も数える）。ハッシュは完全なエスケープ済みの名前の SHA-256 の先頭 16 桁、区切りは `~`（実名では常に `%7E` になるので、短縮した名前が短縮していない名前と一致しない）。古い出力の削除は、短縮した名前と短縮していない名前の両方の接頭辞を所有とみなす（表の増減で短縮の有無が変わっても古いファイルが残らない）。
- 結果: `internal/naming` に `Plan`（DB と表の一覧から、全ファイル名を決める）を足し、`internal/dump` が使う。短縮した DB 部分・表部分は警告に元の名前と短縮後の名前を出す。統合テストは `TestOddNamesAndCaseCollision` の「file name too long is shortened」「long database name keeps schema first」（MySQL 8.0 / 8.4、往復と再実行で古いファイルが残らないことを含む）。単体テストは `internal/naming/plan_test.go`。README の「File name escaping」と「Failure handling」を更新した。
- 受け入れ条件:
  - [x] 255 バイトを超えるファイル名が、255 バイト以内の決定的な名前になる（`%XX` の途中で切れない）。上限以内の名前と既存の出力は変わらない
  - [x] 短縮後のファイル名が別のファイル名と衝突するときだけエラーになる。短縮したときは、元の名前と短縮後の名前を警告に出す
  - [x] ファイル名の辞書順が、DB ごとの「スキーマ → データ」の順を壊さない（`cat dump/<db>.*.sql` で復元できる）ことをテストで確かめる
  - [x] README の「255-byte limit」の記述と、ファイル名の節を更新する

## B-102 [done|P3] 大文字小文字だけが違う名前を、オプトインで衝突しないファイル名にする
- 概要: `Users` と `users` のように、小文字にすると同じになる名前があると全ターゲットで実行が失敗する（大文字小文字を区別しないファイルシステムでの上書きを避けるため）。`--case-safe-names` を足し、ファイル名の ASCII 大文字を `%XX` にエスケープできるようにする。既定は変えない（既存の出力のファイル名を変えない）。
- 仕様:
  - 前提: エスケープは `internal/naming` の `EscapeName` の隣に、ASCII 大文字だけを `%XX`（大文字の 16 進）にする関数を足し、`Plan` に設定を持たせる。`%` が既に `%XX` にエスケープされていること（曖昧にならないこと）を、着手時に `EscapeName` で確かめる。
  - 前提: 付けない実行の古いファイル削除（`Plan.IsOwned`）は、`--case-safe-names` の有無のどちらの形の名前も「この実行の持ち物」と見なすので、切り替えても古いファイルが残らない。
- 結果: `internal/naming` に `EscapeNameCaseSafe`（ASCII 大文字も `%XX` にする）と `NewPlanCaseSafe` を足し、`dump.Options.CaseSafeNames` と `--case-safe-names` で有効にする。付けないときのファイル名は変わらない。`Plan.IsOwned` は、通常の形・大文字をエスケープした形・それぞれの短縮形のすべてを持ち物と見なすので、付ける・外すを切り替えても古いファイルが残らない（別の DB の名前とは重ならないことを `owned_test.go` で確かめた）。統合テストは `TestOddNamesAndCaseCollision` の「case-safe names」（MySQL 8.0 / 8.4。衝突する 2 表の出力、付けない実行の失敗でディレクトリが変わらないこと、衝突が消えた後の切り替えで古い形が消えること）。単体テストは `internal/naming/casesafe_test.go`、`owned_test.go`。README のフラグの表と「File name escaping」を更新した。
- 受け入れ条件:
  - [x] `--case-safe-names` を付けると、ファイル名の ASCII 大文字が `%XX`（16 進は大文字）にエスケープされ、`Users` と `users` が別のファイルになる。付けないときの出力は 1 バイトも変わらない
  - [x] 付けたときも、ファイル名の辞書順が DB ごとの「スキーマ → データ」の順を壊さない。ファイル名が 255 バイトを超える扱いは B-101 に従う
  - [x] `--case-safe-names` を付けたときに古い出力のファイルが残らず、付けない実行との間で切り替えても削除されるべきファイルが削除される（既存の古いファイル削除の動作に合う）ことをテストで確かめる
  - [x] README のフラグの表と、ファイル名の節（大文字小文字の衝突の項）を更新する

## B-103 [done|P3] `DELIMITER` で始まる行を含むトリガーの出力方法を調べる
- 概要: トリガー本体に `DELIMITER` で始まる行があると、`mysql` クライアントがその行をコマンドとして実行してしまうため、`--target mysql` は実行を失敗させる。トリガーを正しく出力できる方法があるか（本体の行頭をずらす方法が文字列リテラルの値を変えないか、クライアントのバージョンごとの挙動、`docker-entrypoint-initdb.d` での復元）を実機で調べ、結果を設計書に書く。コードは変えない。
- 仕様:
  - 前提: 結果は設計書（`docs/superpowers/specs/2026-11-09-mysqldance-design.md`）の 11 節に、クライアントごとの表で書く。コードは変えない（`internal/schemafile/triggers.go:195` の `DELIMITER` の検出も変えない）。
  - 前提: クライアントは Docker の `mysql:8.0` / `mysql:8.4` の `mysql` と、`mariadb` の `mariadb`（`mysql`）。復元は、`mysql` クライアントにパイプする方法と、`/docker-entrypoint-initdb.d` に置く方法の両方で確かめる。
  - 前提: 「本体の行頭をずらす」方法は、文字列リテラルの値が変わる（ずらした空白が値に入る）かを、トリガーを作り直して `SHOW CREATE` と `information_schema` の本体で比べる。
- 結果: 設計書 11 節に記録した。既定のクライアント（8.0.46 / 8.4.13 / MariaDB 11.4.13）は、本体の `DELIMITER` の行をコマンドとして実行しない（`--named-commands` のときだけ実行する）。文字列・コメントの中の行と字下げした行は、そのまま復元できる。危ないのは、引用符とコメントの外の桁 0 の `delimiter` で始まる行だけで、クライアントがその行の改行を落とす。空白を足してずらす方法は、文字列の値を変える。実装は B-207。`SHOW CREATE TRIGGER` との比較は、見ていない（`information_schema` の本体と、入れた行の値で比べた）。
- 受け入れ条件:
  - [x] `mysql` クライアント（8.0 / 8.4 と MariaDB のクライアント）で、`DELIMITER` で始まる行を含む本体（文字列リテラルの中、コメントの中、通常の文の継続行）の復元結果を実機で確かめ、設計書に表で記録する
  - [x] 本体を変えずに出力できる方法があるか、あるならどの方法かを結論として書く。実装は別の項目として積む（この項目では積まない）

## B-104 [done|P3] FLUSH TABLES WITH READ LOCK の権限の説明に `FLUSH_TABLES` を加える
- 概要: B-078 の調査（設計書 13.2 節）で、MySQL 8.4 では `RELOAD` がなくても `FLUSH_TABLES`（動的権限）だけで FTWRL が通り、`BACKUP_ADMIN` だけでは通らないと分かった。エラーは `you need (at least one of) the RELOAD or FLUSH_TABLES privilege(s)`。しかし `source.go` のエラー文言、`--jobs` のヘルプ、README の「Required privilege: RELOAD」は `RELOAD` だけを挙げている。8.0 と 8.x の他の版で `FLUSH_TABLES` が通るかを確かめたうえで、文言を直す。
- 仕様:
  - 前提: 直す場所は `internal/source` のロック失敗のエラー文言（`rg 'RELOAD'` で探す）、`cmd/mysqldance/main.go` の `--jobs` のヘルプ、`README.md` の「Required privilege: RELOAD」の 2 か所。
  - 前提: 統合テストは、`FLUSH_TABLES` だけを付与したアカウントを作る（8.0 / 8.4）。5.7 と MariaDB は `FLUSH_TABLES` が付与できない、または付与しても FTWRL が通らないことを `task test:integration:mysql57` / `:mariadb` で確かめ、結果を設計書 13.2 節に足す。
- 結果: 8.0 と 8.4 で、`SELECT` と `FLUSH_TABLES` だけのアカウントが `--jobs 1` / `--jobs 2` と MyISAM の表のあるダンプ（ロックあり）を実行できた（`TestFlushTablesPrivilegeIsEnough`）。5.7.44 と MariaDB 10.11 / 11.4 は `GRANT FLUSH_TABLES` が構文エラー（1064）。5.6 は試していない（README は 5.7 と MariaDB だけを挙げる）。エラー文言（`lockPrivilegeNote`）、`--jobs` のヘルプ、README の 3 か所（フラグの表、ロックの節、並列の節）を直した。結果は設計書 13.2 節に記録した。
- 受け入れ条件:
  - [x] 実機（8.0 と 8.4）で、`FLUSH_TABLES` だけを持つアカウントが `--jobs 2` と、非 InnoDB の表のあるダンプ（ロックあり）を実行できることを統合テストで確かめる
  - [x] エラー文言、`--jobs` のヘルプ、README の該当 2 か所が、`RELOAD`（8.0 以降は `FLUSH_TABLES` でも可。5.7 と MariaDB は `RELOAD`）と書く。5.7 と MariaDB で `FLUSH_TABLES` が通らないことを確かめて書く

## B-105 [done|P3] `latin1` の列に入った Shift_JIS / EUC-JP など UTF-8 以外の文字コードの扱いを調べる
- 依存: B-081
- 概要: B-081 の案（設計書 14 節）は、`latin1` の列に入った UTF-8 だけを扱う。日本語の古いシステムでは、`cp932` / `EUC-JP` のバイト列を `latin1` の列に入れたものもある（検出の集計では「不正」に分類される）。`--latin1-as-utf8` を文字コードの指定（例: `SPEC=cp932`）に広げる案を、実機で確かめて設計書に書く。コードは変えない。
- 仕様:
  - 前提: 結果は設計書（`docs/superpowers/specs/2026-11-09-mysqldance-design.md`）の 14 節に新しい小節として書く。コードは変えない。
  - 前提: Go の変換は、リポジトリの外の使い捨てのモジュール（スクラッチ）で `golang.org/x/text/encoding/japanese` を使って確かめる。このリポジトリの `go.mod` には足さない。
  - 前提: 試すバイト列は `cp932` の機種依存文字（丸数字など）と `EUC-JP`、`latin1` の列に入った状態を `CAST(col AS BINARY)` で読み、MySQL 8.4 の `latin1` の列で行う。
- 結果: 設計書 14.9 に記録した。`cp932` と `EUC-JP` のバイト列を入れた `latin1` の列を `CAST(col AS BINARY)` で読み、`x/text` で復号すると、機種依存文字・IBM 拡張・半角カナを含めて正しい文字になった（8.4.13）。全コードの照合では、`cp932` は Go が定義する 7,787 コードがサーバーと完全に一致し、サーバーだけが定義するのは外字（`F040`〜`F9FC`）の 1,880 コード。`EUC-JP` は表が違い（JIS と Microsoft の対応の 7 コードと、`F5`〜`FE` 行の 374 コードなど）、`x/text` をそのまま使う案にした。指定の形は `--latin1-as SPEC=ENC`（`--latin1-as-utf8 SPEC` は `SPEC=utf8` の別名）。検出の限界は、乱数の文字列で測った: 3 文字以上なら「UTF-8 として有効」はほぼ確かだが、「`cp932` として復号できた」は UTF-8 のバイト列でも 10 文字で約 14% 成り立つので、文字コードは自動で選ばない。5.7、5.6、MariaDB、8.0 と実データでの率は確かめていない。コードは変えていない。
- 受け入れ条件:
  - [x] `cp932` と `EUC-JP` のバイト列を `latin1` の列に入れた表を、`CAST(col AS BINARY)` で読み、Go の変換で正しい文字になることを 8.4 で確かめる
  - [x] 指定の形（B-081 の `SPEC` の拡張）と、検出の限界（UTF-8 との見分け）を書く

## B-106 [done|P2] MySQL 5.7.44 で `TestTriggers` と `TestTriggersRoundTrip` が失敗するのを直す
- 概要: `task test:integration:mysql57` で、`internal/source` の `TestTriggers` と `internal/dump` の `TestTriggersRoundTrip` が失敗する（B-095 の作業中に、`origin/main`（117d4c7）でも同じ失敗を確認した既存の失敗）。5.7 の `SHOW CREATE TRIGGER` は、書いたとおりの名前を返し、`CREATE DEFINER=`root`@`%` TRIGGER z_first ...` のように名前が逆引用符で囲まれない。そのため、作成順を確かめる判定（`` CREATE TRIGGER `z_first` `` を探す）に合わない。テストが 5.7 の形を想定していないのか、5.7 でのトリガーの出力が実際に正しくないのかを確かめて直す。
- 前提: `task test:integration:mysql57` で再現する。MySQL 5.6 は同じイベントに複数のトリガーを作れないので、この 2 つのテストは 5.6 では skip する（B-095）。
- 結果: 原因はテストの想定の誤りで、出力は正しい。5.7 の `SHOW CREATE TRIGGER` は書いた文をそのまま返すので名前が囲まれないが、囲まれていない名前もそのまま復元できる。両テストの判定を、名前が逆引用符で囲まれていてもいなくても合うようにした（実装は変えていない）。往復テストは、5.7 でも `information_schema.TRIGGERS` の `ACTION_ORDER` を含む定義が復元の前後で一致する。5.7 では、DB 名で修飾して書かれたトリガーが修飾付きのまま出力に入ることを見つけたので、B-107 に積んだ。
- 受け入れ条件:
  - [x] 失敗の原因を、テストの想定の誤りか、出力の誤りかに分けて記録する
  - [x] `task test:integration:mysql57` で `TestTriggers` と `TestTriggersRoundTrip` が通る
  - [x] 5.7 のトリガーの出力が、作成順どおりに復元できることを往復で確かめる（8.0 / 8.4 と同じ条件で）

## B-107 [done|P3] MySQL 5.7 で、DB 名で修飾して書かれたトリガーの出力を修飾なしにする
- 概要: 5.7 の `SHOW CREATE TRIGGER` は、書いたとおりの文を返す（B-106 で確認）。`CREATE TRIGGER db.t ... ON db.b ...` と書かれたトリガーは、5.7 では修飾付きのまま出力に入り、別の DB 名へ復元できない（8.x の出力は修飾なしで、`TestTriggers` が「出力に DB 名を含まない」ことを確かめている）。5.7 で再現させてから、修飾なしにして出力する。
- 仕様:
  - 前提: 5.7 のトリガー本体の修飾の除去は、MariaDB 向けに入れた `schemafile.StripTriggerDB`（`internal/schemafile/triggers.go`）を 5.7 にも効かせる形を第一案にする（B-152）。5.7 の方言で呼ばれているかを着手時に確かめる。
  - 前提: テストは `task test:integration:mysql57`（5.7.44）で先に失敗させる。既存の `TestTriggers`（8.x で修飾が出ないことの確認）は変えない。
- 受け入れ条件:
  - [x] 5.7 で、DB 名で修飾して作ったトリガーの出力に DB 名が含まれず、別名の DB へ復元できることを、失敗するテストを先に書いて確かめる
  - [x] 8.0 / 8.4 の出力は変わらない
- 結果: 着手時に前提を確かめたところ、B-152 で入れた `schemafile.StripTriggerDB` は方言で分けずに全サーバーで呼ばれており（`internal/writer/mysql.go`）、5.7 にも既に効いていた。`TestTriggersCreatedWithDatabaseNameRestoreUnderAnotherName` が `task test:integration:mysql57`（5.7.44）で通り、出力に DB 名が残らず、別名の DB へ復元できる。実装は変えていない（B-152 の「5.7 は同じ変更で直る」の確認のとおり）。

## B-108 [done|P3] 読み取りタイムアウトで切れたときの原因を、Open の後の失敗にも示す
- 依存: B-015
- 概要: `--read-timeout`（B-015）で接続が切れると、ドライバは原因を区別できない "invalid connection" だけを返す（標準エラーに `i/o timeout` を 1 行ログするだけ）。B-015 は `Open` の失敗にだけ「read timeout 内に応答しなかったかも」というヒントを付けた。`Open` の後の失敗（行の読み出し、スキーマやメタデータの取得）には付かず、使い手は原因を辿りにくい。同じヒントを、これらの失敗にも付ける。ヒントは `--read-timeout` を指定したときだけ、「may」と留保して付ける（B-015 の台帳 R-134 と同じ方針）。
- 仕様:
  - 前提: ヒントの文面と付ける条件は、B-015 が `Open` の失敗に付けたものを使い回す（`internal/source` の該当の関数を探して共通にする）。`--read-timeout` を指定したときだけ、「may」と留保して付ける。
  - 前提: 行の読み出しのテストは、MySQL に転送して途中で応答を止める TCP プロキシ（統合テスト）か、挨拶だけ返して止まる偽サーバー（単体テスト）のどちらかで書く。
- 受け入れ条件:
  - [x] 行の読み出し中に読み取りタイムアウトで切れたとき、エラーが読み取りタイムアウトに触れる（応答しないサーバーでのテストで確かめる）
  - [x] スキーマやメタデータの取得（`Tables` / `Views` / `Defs` など）の失敗にも同じヒントが付く
  - [x] `--read-timeout` を指定していない場合、エラーの文は変わらない

## B-109 [done|P3] 接続タイムアウトを `--jobs` の追加接続の確立にも効かせる
- 依存: B-015
- 概要: B-015 の `--connect-timeout` は、最初の接続の確立（TCP 接続・挨拶・ログイン）に `Ping` で効かせている。`--jobs` の追加接続には、TCP 接続の上限（`mysql.Config.Timeout`）しか効かない。`--read-timeout` が 0 のとき、TCP 接続は受けるが挨拶を返さなくなったサーバーに対し、追加接続が待ち続ける。最初の接続は応答したあとの話なので起きにくいが、同じ保証を全ての接続に広げる。
- 仕様:
  - 前提: 最初の接続で `--connect-timeout` を効かせている仕組み（`Ping` に期限を付ける）を、追加接続を開く所（`--jobs` の接続の確立）でも同じ関数で使う。
  - 前提: テストは、TCP 接続は受けるが挨拶を返さない偽サーバー（`internal/source/timeout_test.go` と同じ形）に、`--read-timeout` なしで追加接続を開かせて確かめる。
- 受け入れ条件:
  - [x] `--jobs` の追加接続の確立にも `--connect-timeout` が効き、挨拶を返さなくなったサーバーで指定時間で失敗する（テストは応答しないサーバーで確かめる）
  - [x] `--connect-timeout` と README の記述が、全ての接続に効くことに合っている

## B-110 [done|P3] 権限がなくてサーバーが列挙しないトリガー・ルーチンを黙って落とさない
- 依存: B-047
- 概要: （B-048 のイベントも同じ。`information_schema.EVENTS` は `EVENT` 権限がないと行を返さないと思われる。実機では未確認。）トリガーは `information_schema.TRIGGERS`、ルーチンは `information_schema.ROUTINES` から探す。アカウントに `TRIGGER` や `SHOW_ROUTINE`（`EXECUTE` / `ALTER ROUTINE`）の権限がないと、サーバーはその行を返さないことがある（B-047 のレビューの指摘。実機では未確認）。その場合、ダンプはエラーにならずにトリガーやルーチンを出力から外し、前回のファイルも古いファイルとして消す。`SHOW CREATE` の結果が NULL のときだけエラーにしているので、列挙されなかったものには効かない。実機（8.0 / 8.4）で、`SELECT` だけを持つアカウントが何を見るかを確かめ、見えない場合の検出方法（`SHOW GRANTS` の確認、または別のカタログとの突き合わせなど）を決める。
- 仕様:
  - 前提（質問の答え）: 権限がなくて列挙されないトリガー・ルーチン・イベントを検出したら、**エラーで止める**（警告で続けない）。メッセージには、足りない権限（`TRIGGER`、`SHOW_ROUTINE` / `EXECUTE`、`EVENT` など）を挙げ、出力ディレクトリに触る前に失敗させる。出力から外すためのフラグは、必要になったら別の項目にする。
  - 前提: 検出の方法（`SHOW GRANTS`、別のカタログとの突き合わせなど）は、実機で `SELECT` だけを持つアカウントが何を見るかを確かめてから決める。権限が足りているのにエラーになる（誤検出）ことがないこと。決めた方法と理由を設計書 11 節に書く。
  - 前提: 対象は 8.0 / 8.4（`task test:integration`）。5.7 と MariaDB は、同じ挙動かを確かめて記録するだけで、違えば別の項目にする。
- 受け入れ条件:
  - [x] 権限が足りないアカウントで、トリガーとルーチンが列挙されるかを実機で確かめ、結果を設計書 11 節に記録する
  - [x] 列挙されない場合、黙って落とさずにエラーにする（再現テストを書く。トリガー・ルーチン・イベントの 3 種類）
  - [x] README の記述が挙動に合っている

## B-111 [done|P3] `--definer=strip|keep` でビュー・トリガー・ルーチン・イベントの DEFINER を選べるようにする
- 概要: （B-048 のイベントも同じ仕組みで `DEFINER` を除く。イベントには `SQL SECURITY` がなく、常に定義者の権限で動くので、復元するのが管理者だと全イベントが管理者の権限で動く。これを避けるには `keep` を使うか、B-048 で README に書いた `event_scheduler=OFF` で復元する。B-048 のセキュリティ指摘より。）今は `schemafile.StripDefiner` でビュー・トリガー・ルーチンの `DEFINER=...` を常に除く（復元先にダンプ元のユーザーがいなくても作れ、ユーザー名が出力に入らないため）。元の `DEFINER` を残したい利用者向けに、`--definer=strip`（既定）と `--definer=keep` を選べるようにする。3 種類は `internal/writer/mysql.go` の同じ仕組み（`StripDefiner`）を通るので、1 つのフラグで扱う。`keep` のときの復元は、`DEFINER` のユーザーが復元先にいることが前提（いないと `CREATE` がエラー 1449 で失敗する）。
- 仕様:
  - 前提: フラグは `cmd/mysqldance/main.go` で受け、`dump.Options` から `internal/writer/mysql.go` の `StripDefiner` の呼び出しに渡す。`keep` のときは `StripDefiner` を通さない。イベントも同じフラグで扱う。
  - 前提: `keep` の統合テストは、`DEFINER` のユーザーを復元先に先に作ってから復元する。
  - 前提: `--definer` は `--target sqlite` / `postgres` では何もしない（エラーにしない）。
- 受け入れ条件:
  - [x] `--definer=strip`（既定）は今と同じ出力で、`--definer=keep` はビュー・トリガー・ルーチンの `DEFINER=...` を `SHOW CREATE` のまま残す
  - [x] 不正な値は使い方のエラー
  - [x] `--target sqlite` / `postgres` ではビュー・トリガー・ルーチンを出さないので、`--definer` は何もしない（README に書く）
  - [x] `keep` の出力も決定的で、`DEFINER` のユーザーがいる復元先で復元できる（統合テスト）
  - [x] README の使い方と、`DEFINER` の記述（「Stored routines」「Triggers」「Limitations」）をフラグに合わせる
- 結果: `--definer=strip|keep` を足した。`keep` は `dump.Options.KeepDefiner` から `writer.MySQL.WithKeepDefiner` に渡り、ビュー・ルーチン・イベント・トリガーの `DEFINER` を `SHOW CREATE` のまま残す。トリガーの見出しの解析（`StripTriggerDB`）は `DEFINER` 付きでも読めるようにした。統合テスト `TestKeepDefinerRoundTrip` が、`DEFINER` のユーザーがいる復元先で復元して `information_schema` の `DEFINER` を確かめる。

## B-112 [done|P3] `--sql-security=keep|invoker` でビュー・ルーチンの `SQL SECURITY` を書き換えられるようにする
- 概要: `DEFINER` を除くと、`SQL SECURITY DEFINER`（既定）のビューとルーチンは、復元したユーザーの権限で動く。復元するのが管理者だと、元の定義者より高い権限で動く。オプトインで `SQL SECURITY INVOKER` に書き換えられるようにする（`--sql-security=keep`（既定）と `--sql-security=invoker`）。書き換えるとビューの見え方など定義の意味が変わるので、既定は書き換えない。トリガーには `SQL SECURITY` がないので対象外。
- 仕様:
  - 実機で確かめた（MySQL 8.4 / 5.7.44、MariaDB 10.11。`SHOW CREATE`）:
    - ビューは、どの版でも `SQL SECURITY DEFINER` か `SQL SECURITY INVOKER` を必ず書く（`CREATE ALGORITHM=UNDEFINED DEFINER=... SQL SECURITY DEFINER VIEW ...`）。書き換えは、ヘッダーのこの語の置き換え。
    - ルーチンは、`DEFINER`（既定）のときは `SQL SECURITY` を**書かない**。`INVOKER` のときだけ、シグネチャ行の次に 4 つの空白で字下げした `SQL SECURITY INVOKER` の行が出る（8.4 / 5.7.44 / MariaDB 10.11 で同じ）。本体は、字下げの無い行から始まる。したがって、ルーチンの `invoker` は「行を足す」処理になる。
  - ルーチン: 特性の行に `SQL SECURITY INVOKER` が既にあれば何もしない。無ければ、シグネチャ行（`CREATE ... PROCEDURE|FUNCTION name(...) [RETURNS ...]`）の末尾の改行の直前に、`\n    SQL SECURITY INVOKER` を足す。シグネチャ行の終わりは、引用符・バッククォート・括弧の外の最初の改行とする（`ENUM('a\nb')` のような型の中の改行で誤らない）。`DETERMINISTIC` などの特性の順序は問われない。
  - 前提: ビューは、ヘッダー（`VIEW` より前）にある `SQL SECURITY DEFINER` だけを置き換える。`DEFINER=...` の有無（B-111 の `keep` / `strip`）に依らず動く。`schemafile.StripDefiner` の隣に、同じ流儀（本体に触れない）で関数を足し、`internal/writer/mysql.go` の `WriteViews` と `WriteRoutines` から、`StripDefiner` の後に呼ぶ。
  - 前提: フラグは `cmd/mysqldance/main.go` で受け、`dump.Options` から `writer.MySQL` に渡す。`--target sqlite` / `postgres` では、ビューを別の変換で出し（`SQL SECURITY` は落とす）、ルーチンは出さないので、何もしない（エラーにしない）。
  - 前提: B-111 とは独立で、どちらが先でも動く。
- 受け入れ条件:
  - [x] `--sql-security=keep`（既定）は今と同じ出力。`invoker` は、ビューの `SQL SECURITY DEFINER` を `SQL SECURITY INVOKER` にし、ルーチンは上記のとおり `SQL SECURITY INVOKER` の行を足す（既に `INVOKER` のものは変えない）
  - [x] 本体や文字列の中の `SQL SECURITY DEFINER` という文字列、`ENUM` の型の中の改行を含むシグネチャは、書き換えを誤らない（単体テスト）
  - [x] 不正な値は使い方のエラー。`--target sqlite` / `postgres` では何もしない（README に書く）
  - [x] `invoker` の出力が決定的で、復元して `information_schema` の `VIEWS.SECURITY_TYPE` と `ROUTINES.SECURITY_TYPE` が `INVOKER` になる（統合テスト。`SQL SECURITY DEFINER` を明示したビューと、何も書かないルーチンの両方）
  - [x] README に、意味が変わること（ビューの見え方、権限）を書く
- 結果: `--sql-security=keep|invoker` を足した。`invoker` は `dump.Options.SQLSecurityInvoker` から `writer.MySQL.WithSQLSecurityInvoker` に渡り、ビューは `schemafile.ViewSecurityInvoker` でヘッダーの `SQL SECURITY DEFINER` を置き換え、ルーチンは `schemafile.RoutineSecurityInvoker` でシグネチャ行の次に `SQL SECURITY INVOKER` の行を足す（既に `INVOKER` なら変えず、明示された `DEFINER` の行は置き換える）。読めない見出し・シグネチャはエラーにする。統合テスト `TestSQLSecurityInvokerRoundTrip` が、復元して `VIEWS.SECURITY_TYPE` と `ROUTINES.SECURITY_TYPE` を確かめる（MySQL 8.0 / 8.4）。

## B-113 [done|P3] SQLite 向けのビューの注意の警告を、列の型と照合順序を使って正確にする
- 依存: B-062
- 概要: B-062 の SQLite 向けビューの注意の警告は、構文だけで決める（文字列リテラル、`LIKE`、`GROUP BY` など）。列の型を知らないため、次の差は警告されない。`DECIMAL` / `BIGINT UNSIGNED` / `BIT(64)` の列は SQLite では `TEXT` なので、整数との比較（`price > 5`）や算術（`price + tax`）の結果が MySQL と変わる。大文字小文字を区別しない照合順序の文字列列どうしの比較（`a.name = b.name`、`IN`、`MIN` / `MAX`、`JOIN ... ON`）が、SQLite では 1 バイトずつの比較になる。ビューが読む列の型と照合順序（`source.TableDef`）を使って、該当するビューに理由つきの警告を出す。B-062 のレビューで指摘された。
- 仕様:
  - 実機で確かめた（MySQL 8.4、MariaDB 10.11。`SHOW CREATE VIEW`）: ビューの列は、必ず `` `別名`.`列` `` と修飾して書かれる（`` from (`t` `a` join `u` `b` on(...)) ``）。表の別名は FROM / JOIN の `` `表` `別名` `` で分かる。派生表（`from (select ...) `x```）とビューを読むビュー（`` from `v1` ``）の列は、修飾が派生表・ビューの別名になる。
  - 列の解決: 修飾された列を、FROM / JOIN の別名から同じ DB の表（`sc.Defs`）の列に引く。派生表・ビューの列、引けない列は「型が分からない」ものとして扱い、新しい警告の理由にしない（今の構文だけの警告は、そのまま出る）。README に、この限界を書く。
  - 前提: 列の照合順序は `source.ColumnDef` に無い。`defColumns`（`internal/source/dialect.go`）の 4 つの方言（8.x、5.7、5.6、MariaDB）に `COLLATION_NAME`（と `CHARACTER_SET_NAME`）を足して `ColumnDef.Collation` / `CharacterSet` に読む（B-166 の `fixed` の文字集合の検査も使う。先に入った方が足す）。
  - 「数値を TEXT で持つ列」: `sqliteType` が `TEXT` を返す `decimal` / `numeric`、`bigint unsigned`、幅が 64 以上の `bit`。この列が次の位置にあるとき警告する: 比較演算子（`=` `<` `>` `<=` `>=` `<>` `!=`）または算術演算子（`+` `-` `*` `/` `%`）の隣のオペランド、`BETWEEN` の項、`SUM` / `AVG` / `MIN` / `MAX` / `ROUND` / `ABS` の引数。理由の文言は、列を `TEXT` で持つことと、比較・算術が文字列として行われる（SQLite）ことを言う。
  - 「大文字小文字を区別しない文字列の列」: 文字列型（`char` / `varchar` / `text` 系 / `enum` / `set`）で、`Collation` が `_ci` で終わるもの。この列が、別の解決できた文字列の列と比較演算子（`=` `<` `>` `<=` `>=` `<>` `!=`、`JOIN ... ON` の中も同じ）で比べられている、または `MIN` / `MAX` の引数にあるとき警告する。リテラルとの比較は、今の「a string literal」の警告に任せる。
  - 範囲外（README に書く）: `IN (副問い合わせ)`、`CASE`、上記以外の関数の引数、派生表・ビューの列。
  - 警告は `sqliteDialect` のビューだけ（PostgreSQL 向けの警告は変えない）。理由は `cautionOrder` に足し、報告の順序を決定的に保つ。
- 受け入れ条件:
  - [x] `DECIMAL` / `BIGINT UNSIGNED` / `BIT(64)` の列を、比較・算術・上記の関数の引数に使うビューが、理由つきの警告になる
  - [x] 大文字小文字を区別しない照合順序の文字列列どうしの比較（`JOIN ... ON` を含む）と `MIN` / `MAX` を含むビューが、理由つきの警告になる
  - [x] 該当しないビュー（整数・`_bin` の列、別名が派生表の列、リテラルだけの比較）の警告は増えない。出力は決定的
  - [x] 4 つの方言のカタログから `Collation` を読む（統合テスト。8.0 / 8.4 と、`task test:integration:mysql57` / `mysql56` / `mariadb`）
  - [x] README の SQLite の節の、ビューの注意を、上記の範囲と限界に合わせて更新する

## B-114 [done|P3] SQLite 向けの出力で、親テーブルが出力されない外部キーを警告して落とす
- 依存: B-036
- 概要: B-063 のレビューで指摘された（B-063 以前からの挙動）。`writeSQLiteTable` は、親が `sc.Defs` に無い（出力されない）外部キーをそのまま出力する。親が存在しない SQLite ファイルになり、外部キーを有効にすると子への書き込みが `no such table` で失敗する。PostgreSQL のライタは、親が出力に無い外部キーを理由つきの警告にして落とす（`byName`）。SQLite もこれに揃え、警告して落とす。
- 仕様:
  - 親が出力されない = `fk.RefTable` が `sc.Defs` に無い。`Snapshot.Defs`（`internal/source/def.go`）は、`--exclude-table` で外した表とビューを含めないので、外した表を親にする外部キーが、今はそのまま出力される。
  - 前提: 判定の順序は `writeSQLiteTable` の今の順（別 DB の参照 → 生成列 → 親の有無 → 親のキー（`isSQLiteParentKey`）の順）に、「親が `defs` に無い」を、`isSQLiteParentKey` の前に足す。`defs[fk.RefTable]` の引き方（完全一致）は今のまま変えない。「親を読んでいなければ判定しない」という `writeSQLiteTable` のコメントは、この項目で直す。
  - 警告の文言は PostgreSQL のライタに揃える（`foreign key X references table Y, which is not output`）。自己参照（親が自分）は `defs` にあるので変わらない。
- 受け入れ条件:
  - [x] 親テーブルが出力されない（`--exclude-table` で外した）外部キーは、出力せず、理由つきの警告になる（単体テスト）
  - [x] 親テーブルが出力される外部キー（自己参照を含む）の出力は変わらない
  - [x] 外した親を持つ子の表を含む出力を SQLite に復元し、外部キーを有効にして子へ書き込める（統合テスト。SQLite の統合テストがある場合。無ければ単体テストで足りる）
  - [x] README の SQLite の節を、外部キーの扱いに合わせて更新する

## B-115 [done|P3] 調査: PostgreSQL 向けのビューの静的検査で、式の型を推論するか、検査を広げるかを決める
- 依存: B-064
- 概要: B-064 の検査は、確実に通らない形だけを見る。PostgreSQL が `CREATE VIEW` で拒否しうる次の形は、まだ見ていない（または過剰に拒否している）: `HAVING` / `ORDER BY` の中の、`GROUP BY` に入っていない列、`CASE` の枝・`UNION` の枝・列同士の比較での boolean 列と整数列の混在、別名つきテーブルの主キーによる `GROUP BY` の依存、別のビューを通して読む boolean 列、列名だけで判定している boolean 列・生成列の、別テーブルの同名の列による過剰な拒否、`GROUP BY` の列だけでできた式（`UPPER(t.a)` など）の `SELECT`。式の型を推論するか、形ごとに検査を足すかの方針を決め、設計書に書く。コードは変えない。形ごとの実装は B-217 / B-218 / B-219 / B-220。
- 仕様:
  - ユーザーが選択: **式の型を推論せず、形ごとに検査を足す**。トークン列（`viewTok`）だけでは名前の解決も式の型も確かでなく、推論器は SQL の文法をかなり読むことになって 1 項目に収まらない。方針は次のとおり。(1) 確実に拒否される形だけを、理由つきの警告にして出力しない（今の B-064 と同じ）。(2) 拒否されるか判断できない形は出力し、注意の警告を出す。(3) 最後の保証は、PostgreSQL の統合テスト（`task test:integration:postgres`、14〜18）で、出力したビューが実際に作れることを確かめる。(4) 拒否と出力の判断を、設計書に形ごとの表（形、判断、理由、確かめた版）で残す。
  - 前提: 形ごとの実装は B-217（`HAVING` / `ORDER BY` の中の `GROUP BY` に入っていない列）、B-218（boolean 列と整数列の混在）、B-219（`GROUP BY` の依存の判定）、B-220（列名だけで判定している boolean 列・生成列の過剰な拒否）。共通の土台として、`FROM` の別名とテーブルの対応（どの列がどのテーブルのものか）を解決する小さな部品を、B-220 で作り、B-218・B-219 が使う。
  - 前提: PostgreSQL 14〜18 に実際にビューを作らせて、各形が拒否されるか、版で違うかを確かめる（実機。`internal/writer/postgresview.go` の `checkBool`、`checkGroupBy`、`checkBranchGroupBy` の拒否の根拠を、版ごとに表に載せる）。結果は設計書の新しい節に書く（PostgreSQL 向けのビュー、B-064 の設計の続き）。
  - 前提: コードは変えない。B-217〜B-220 の仕様の確定（`refine-backlog`）は、この結果を見てから行う。
- 受け入れ条件:
  - [x] B-115 の概要に挙げた各形について、PostgreSQL 14〜18 の実機で `CREATE VIEW` が拒否されるか、版によって違うかを記録する（形、版、結果、エラーの文言）
  - [x] 形ごとの判断（拒否する、注意の警告で出力する、出力する）を、理由とともに設計書に表で書き、「型を推論しない」方針と、共通の部品（別名とテーブルの対応）の置き場所を書く
  - [x] B-217〜B-220 の概要が、この方針と食い違わないことを確かめ、食い違う場合はその項目の概要を直す
- 結果: 設計書 21 節に、実機（PostgreSQL 14.25 / 15.20 / 16.16 / 17.12 / 18.7、MySQL 8.4.13）の結果と判断の表を書いた。67 の形で版による違いは無かった。MySQL の `HAVING` は `SELECT` 句の列しか読めないので、B-217 の概要を `ORDER BY` と`HAVING` の別名に直し、B-218・B-219 の依存に B-220 を足した。


## B-116 [done|P2] ストアド関数を呼ぶビューを復元できるようにする
- 概要: ビューは `<db>.00-schema.sql`、ルーチンは `<db>.15-routines.sql` に出るので、復元ではビューが先に作られる。MySQL は `CREATE VIEW` の時点で、本文が呼ぶストアド関数があるかを確かめる。ストアド関数を呼ぶビューがあると、`docker-entrypoint-initdb.d` の復元がそこで止まる。ビューをルーチンの後に作る形にする。
- 仕様:
  - 実機で確認済み（MySQL 8.4）: 存在しない関数を呼ぶビューの `CREATE VIEW` は `ERROR 1305 (42000): FUNCTION db.f does not exist` で失敗する。8.0 は統合テストで確かめる。
  - ビューは、`--target mysql` では全 DB で `<db>.17-views.sql` に分ける。`00-schema.sql` にはテーブルだけを残す。ビューが無い DB には 17 のファイルを作らず、前回のものは古いファイルとして消す。
  - ファイル名の順は `10-data` < `15-routines` < `17-views` < `20-triggers` < `25-events`。ビューの依存順（`CREATE VIEW` の並び）は今のまま。
  - 17 のファイルの先頭は、他のファイルと同じ固定のヘッダー（`SET` 群と `USE`）にする。
  - `--target sqlite` / `--target postgres` は変えない（ルーチンを出さず、ビューは今のスキーマファイルのまま）。
  - 既存のダンプは、ビューが `00-schema.sql` から `17-views.sql` へ移るため、一度だけ大きな差分が出る。README に書く。
  - 前提: ビューの出力は `internal/writer/mysql.go` の `WriteSchema` が担い、ファイル名は `internal/naming/plan.go` の `Plan` が持つ（`RoutinesFile` と同じ形で `ViewsFile` を足す）。`TriggerWriter` などと同じく、任意のインターフェース（例: `ViewWriter`）で `dump.go` の `writeExtraFiles` に載せる。
  - 前提: `Unknown database` など、ビューが他の DB を読む場合の警告（README「No order between databases」）は、ファイルの名前を変えるだけで内容は変えない。
- 結果: `--target mysql` のビューを `<db>.17-views.sql` に分けた（`internal/naming` の `ViewsFile`、`internal/schemafile` の `WriteViews`、`internal/writer` の `ViewWriter` と `MySQL.WriteViews`、`internal/dump` の `extraFiles`）。`00-schema.sql` はテーブルだけになった。統合テストは `internal/dump/views_test.go` の `TestViewCallingStoredFunctionRoundTrip` と `TestNoViewsNoFileAndStaleFileRemoved`（MySQL 8.0 / 8.4）。README の「Output format」「Views」「Stored routines」「Re-dumping and removing stale files」「No order between databases」を更新した。
- 受け入れ条件:
  - [x] ストアド関数を呼ぶビューを持つ DB を、ダンプして復元する統合テストがある（失敗するテストを先に書く。8.0 / 8.4）
  - [x] 復元したビューが、元のサーバーと同じ行を返す
  - [x] `--target mysql` の出力で、ビューは `<db>.17-views.sql` にあり、`00-schema.sql` に `CREATE VIEW` が無い。ビューが無い DB に 17 のファイルは無い
  - [x] ビューの依存順と、古いファイルの削除（ビューやルーチンが無くなったとき）が、今と同じく正しい
  - [x] `--target sqlite` / `--target postgres` の出力は 1 バイトも変わらない
  - [x] README の「Output format」「Stored routines」「Re-dumping and removing stale files」を出力に合わせ、ビューの移動で差分が出ることを書く

## B-117 [done|P3] ドライバのログを `slog` に通す
- 概要: `go-sql-driver/mysql` は、読み取りタイムアウトなどを自前のロガーで標準エラー出力に書く（README の `--read-timeout` の説明にある `i/o timeout` の行）。この行は `--log-format json` でも素のテキストで、`--log-level` も効かない。`mysql.Config.Logger` に、`slog` へ渡すアダプタを設定する。
- 仕様:
  - 前提: 設定する場所は `internal/source/connect.go` の `mysql.NewConnector(mc)` の前（`mc.Logger`）。ロガーは同じ関数の `lg`（`cfg.Log` に接続先の `host` / `port` を付けたもの。`cfg.Log` が nil のときは `slog.DiscardHandler`）を使う。`scan-k` など `source.Open` を通る経路にも効く。
  - 前提: ドライバの `Logger` は `Print(v ...any)` だけを持つ（`go-sql-driver/mysql` v1.10.2 の `errors.go`）。アダプタは `fmt.Sprint(v...)` を `WARN` のレコードにする。メッセージは固定の `mysql driver`、ドライバの文は属性 `message` に入れる。`--log-level error` では出ない。
  - 前提: 漏れの防止として、文に接続のパスワード（空でないとき）が含まれていたら `***` に置き換える。DSN は組み立てないので入らない。それ以上の加工（行頭の `[mysql] ` の除去など）はしない。
  - 前提: `mysql.SetLogger`（プロセス全体）は使わない。接続ごとの `mc.Logger` だけを設定し、テストが並列でも干渉しないようにする。
  - 前提: README の `--read-timeout` の説明の「the driver logs `i/o timeout` to standard error」を、`WARN` のレコードで出ると直す。
- 受け入れ条件:
  - [x] アダプタが `WARN` で出力し、`--log-format json` では JSON、`--log-level error` では出ない（単体テスト）
  - [x] パスワードを含む文がレコードに出ない（単体テスト。パスワードが空のときは置換しない）
  - [x] `source.Open` の接続がこのアダプタを使う（`mc.Logger` が設定される。単体テスト）
  - [x] README の `--read-timeout` の説明を合わせる

## B-118 [done|P3] `utf8mb4` に変換できない文字が `?` に化けるかを調べる
- 概要: 行は `SET NAMES utf8mb4` で読むので、サーバーが列の文字コードから `utf8mb4` に変換する。`sjis` / `cp932` / `ujis` / `gbk` / `big5` などの列に、Unicode に対応のないバイト列（未定義の符号、外字）があると、サーバーはエラーにせず `?` に置き換えて返すと思われる（コードレビューでの指摘。実機では未確認）。そうなら「黙って落とさない」に反する。実機で確かめ、検出の方法と費用を設計書に書く。コードは変えない。B-081（`latin1` の列に入った UTF-8）と B-105 とは原因が別。
- 仕様:
  - 前提: 実機（MySQL 8.4）で確かめた事実（設計書 11 節に、再現手順とあわせて書く）。(1) 文字集合の中で構造は正しいが、符号が割り当てられていないバイト列（`cp932` の `0x8540`、`sjis` の `0x8540` と `0xFA40`、`ujis` の `0xA9A1`、`gbk` の `0xFEFE` と `0xA2E3`、`big5` の `0xF9FE` と `0xA3E1`）は、列にそのまま保存され、`SET NAMES utf8mb4` で読むと、エラーも警告も出さずに `?`（`0x3F`）になって返る。本物の `?` と区別がつかず、「黙って落とさない」に反する。(2) 構造が壊れたバイト列（`cp932` の `0x8130` や `0xFD` など）は、`sql_mode` が空でも保存の時点で切り捨てられ（警告 1366）、列には入らないので、読む側の問題にならない。(3) 検出は `CONVERT(CONVERT(col USING utf8mb4) USING <文字集合>) = col`（照合順序の影響を避けるため `COLLATE <文字集合>_bin` で比べる）が 0 になる行で分かる。割り当てのある符号（`cp932` の `0x82A0`、`0xFA40`、`ujis` の `0x8FA2AF`）は往復で一致する。
  - 前提: 上の実機の確認は着手時に、`task test:integration` と同じ MySQL 8.4 で再現する（コンテナで足りる。コードは変えない）。残る作業は、読み出しの速度への影響の測定と、検出の方法の案の記録。
  - 前提: 案は次の 3 つを比べる。(a) `CONVERT` の往復の比較を、読み出しの SQL の `SELECT` の列に足す（サーバー側の CPU が増える。非 ASCII の文字集合の列だけに限る）、(b) `CAST(col AS BINARY)` で読み、クライアント側で文字集合ごとの表を引いて変換する（表の実装と保守が要る）、(c) 本ツールは検出せず、`check`（設計書 13 節）の C12 と同じ形の検査項目として、ダンプの前に集計で知らせる（読み出しは変えない）。速度への影響は、`cp932` の列を持つ数百万行の表で、(a) の有無のダンプ時間を測って書く。
  - 前提: コードは変えない。結果は設計書 11 節に書く（B-081 の 14 節と B-105 の 14.9 と原因が別である旨を書き添える）。
- 受け入れ条件:
  - [x] 8.4 で、`cp932` / `sjis` / `ujis` / `gbk` / `big5` の列に割り当てのないバイト列を入れ、現在のバイナリのダンプで値が `?` になること（警告もエラーも出ないこと）を記録する
  - [x] 検出の案 (a)(b)(c) の長所・短所と、(a) の読み出しの速度への影響（測った値）を書く
  - [x] 結果を設計書 11 節に書く
- 結果: 設計書 11 節に記録した。8.4 で、割り当てのない符号（cp932 0x8540、sjis 0x8540 と 0xFA40、ujis 0xA9A1、gbk 0xFEFE、big5 0xF9FE など）は警告もエラーもなく ? になる。検出は CONVERT の往復の比較で分かる。(a) は 4,000,000 行 × 3 列の SELECT で約 1.8〜1.9 倍。(c)（check の検出）は 3 列を 1 つの問い合わせにして約 3.3 秒。元のバイト列を `_cp932 X'8540'` のような文字集合つきの 16 進リテラルで出せば、復元で元のバイト列に戻ることを 8.4 で確かめた。案は、これをダンプの既定の動作にする（`--target mysql`）。`--target sqlite` / `postgres` はエラーで止まり、置き換えを指定できる。実装は B-233 から B-236。

## B-119 [done|P2] `--exclude-table` でテーブルを出力から外せるようにする
- 概要: 出力を Git で管理すると、セッションの表、ログの表、個人情報の表を外したい場面があるが、今は DB 単位でしか選べない。`--exclude-table DB.TABLE`（繰り返し指定できる。完全一致で、ワイルドカードなし）を足し、その表のスキーマとデータを出力しない。前回のダンプにあったその表のデータファイルは、古いファイルとして消える（今の動作のまま）。
- 仕様:
  - 形式は `--exclude-table DB.TABLE`。最初の `.` で DB と表に分ける（DB 名に `.` を含むものは対象外とし、README に書く）。繰り返し指定できる。大文字小文字は、サーバーの `lower_case_table_names` に従った表の名前の比較（既存のカタログのクエリの比較）に合わせる。
  - 検証は `source.Open` の中（出力先に触る前）で、`DB.TABLE` が dump 対象の DB の実在する基底表であることを確かめる。存在しない表、ダンプしない DB の表、ビューは、使い方のエラー（`errUsage`）にする。エラーの文言は、どの指定が原因かを含める。
  - 外した表のトリガーは出力しない。外した表を読むビューと、外した表を参照する外部キーは、理由つきの `WARN`（`database=` 属性つき）にし、ダンプは続ける。出力の扱いは今のライタの規則に従い、ビューと外部キーは `--target mysql` ではそのまま出す（復元で失敗しうることを警告の文言と README に書く）。
  - ロックの判断（非 InnoDB の表があれば `FLUSH TABLES WITH READ LOCK`）は、外した表を数えたままにする。外した表が非 InnoDB でも、判断は変えない（README に書く）。
  - 前提: 表の一覧は `internal/source` の `Snapshot.Tables` が返し、DB の検査は `source.Open` が行う（`internal/dump/dump.go` の `Run` が呼ぶ）。除外は `Tables` の結果の後、`dump.Options` に新しい欄（例: `ExcludeTables`）を足して渡す。`cmd/mysqldance/main.go` のフラグ解析は繰り返し指定できる形（`flag.Value`）で足す。
  - 前提: 外した表のデータファイルの名前は、`naming.Plan` に渡さない。前回の出力の古いファイルは、既存の `removeStale` が消す。
- 受け入れ条件:
  - [x] 指定した表は、`CREATE TABLE` もデータファイルも出力されず、その表のトリガーも出力されない。指定しない実行の出力は 1 バイトも変わらない
  - [x] 存在しない表、ダンプしない DB の表、ビューの指定は、出力先に触る前に使い方のエラーになる（打ち間違いを黙って通さない）
  - [x] 外した表を読むビューと、外した表を参照する外部キーは、理由つきの警告になる（`--target` ごとの出力の扱いは今のライタの規則に従う）
  - [x] 外した表が非 InnoDB でも、ロックの要否の判断は変えない（README に書く）
  - [x] README のフラグの表と「Re-dumping and removing stale files」を更新する

## B-120 [done|P3] `--no-data-table` でテーブルのスキーマだけを出力できるようにする
- 依存: B-119
- 概要: 表の定義は復元先に要るが、行は要らない（または出したくない）表のために、`--no-data-table DB.TABLE` を足す。指定の形と検証は B-119 と同じ。スキーマは出力し、データファイルはヘッダーだけ（行のない表と同じ形）にする。行は読まない。
- 仕様:
  - 前提: フラグ `--no-data-table DB.TABLE`（繰り返し指定できる。完全一致、ワイルドカードなし）。指定の解析と検証は `--exclude-table` と共通の関数（`internal/source/exclude.go` の `checkExcludeSpecs`、`resolveExcludes`、`SplitTableSpec`）を使い、存在しない表・ダンプしない DB の表・ビューは出力先に触る前に使い方のエラー（`errUsage`）にする。
  - 前提: 同じ表を `--exclude-table` と `--no-data-table` の両方に指定したら、どちらの指定かが分かる使い方のエラーにする。
  - 前提: 渡し方は `--exclude-table` と同じ形で、`source.Config` と `dump.Options` に `NoDataTables` を足す。`internal/dump/dump.go` の表ごとの書き出し（`r.EachRow` を呼んで `rw.Write` する所）は、この表では `EachRow` を呼ばず、データファイルは行のない表と同じ内容（ライタが `Close` したときのヘッダーだけ）になる。スキーマ、トリガー、ビュー、外部キーは今のまま出力する。`SELECT` は実行しない。
  - 前提: ログ: `table dumped` に `data=skipped` を足し（読んだ表には出さない）、`rows` は 0。指定しない実行のログと出力は変わらない。
  - 前提: ロックの判断（非 InnoDB の表があれば `FLUSH TABLES WITH READ LOCK`）は、この表を数えたままにする（`--exclude-table` と同じ。README に書く）。行を読まなくても、スキーマの一貫性のためにスナップショットは同じ。
  - 前提: マスク: `--no-data-table` の表に `--mask-rules` のルールがあれば、ダンプの前にエラーにする（書いても効かない指定は打ち間違いとして拒否する。`--exclude-table` の表のルールと同じ扱い）。`--strict-columns` は、この表の列を決定の要らない列とみなす（値を出さないため）。`scan` / `scan-k` には足さない（`--exclude-table` を使う）。
  - 前提: データファイルは出力されるので、前回のダンプのデータファイルは古いファイルにならない（行のない内容で置き換わる）。
- 受け入れ条件:
  - [x] 指定した表は、スキーマファイルに `CREATE TABLE` が出て、データファイルは行のない表と同じ内容になる。その表への `SELECT` は実行されない（文の記録で確かめるテスト）
  - [x] 存在しない表・ダンプしない DB の表・ビューの指定と、同じ表を `--exclude-table` と両方に指定する場合は、出力先に触る前に使い方のエラーになる。`--mask-rules` がその表のルールを持つ場合もエラーになる
  - [x] `table dumped` のログで、行を読まなかったこと（`data=skipped`）が分かる。指定しない実行の出力とログは変わらない
  - [x] README のフラグの表と「Re-dumping and removing stale files」を更新する

## B-121 [done|P3] ダンプの判定を「全部を返す関数」と「先頭を返す包み」に分ける
- 概要: `mysqldance check`（設計書 13 節）の実装の 1 つ目（13.9 の 1）。検査は問題を全部挙げ、ダンプは最初の 1 つで止まる。判定を共有するため、`Finding` の型を足し、既存の判定（`checkTableType`、`checkAllColumnsVisible`、`firstNonInnoDB`、ビューの定義の可視性、ファイル名の長さと衝突）を、結果の列を返す関数と、先頭を返す包みに分ける（13.7 の表）。動作は変えない。
- 仕様:
  - 前提: `Finding` 型は新しいパッケージ `internal/finding` に置く（型だけで、ほかのパッケージに依存しない。`internal/source` と `internal/dump` の両方から使え、後の `check` も同じ型を使う。`source` が `check` を import すると循環するため）。欄は設計書 13.5 のとおり: `ID`（`C05` など）、`Severity`（`error` / `warn` / `info` / `ok` / `unknown`）、`Scope`（`server` / `database` / `table` / `column`）、`Object`、`Message`、`Recommend`（文字列の並び）。
  - 前提: 分ける対象と、結果の列を返す関数の置き場所（13.7 の表。関数名は実装時に決める）: C07 `checkTableType`（`internal/source/catalog.go`）、C05 `checkAllColumnsVisible`（同）、C06 `firstNonInnoDB`（`internal/source/connect.go`。「最初の 1 つ」を「全部」にした版）、C04 ビューの定義が読めるか（`Snapshot.Views`、`internal/source/catalog.go`）、C15 ファイル名の長さと大文字小文字の衝突（`internal/dump/dump.go` の `claim`）。ダンプは「`error` の結果があれば、その先頭の `Message` をエラーにして返す」包みを使い、今のエラーの文言を変えない。
  - 前提: 動作と出力は変えない。包みが返すエラーの文言（`errors.Is` / `errors.As` で見られる型を含む）が今と同じであることを、既存のテストで確かめる。検査（`check`）の本体は B-122 以降。
- 受け入れ条件:
  - [x] `internal/finding` に `Finding` が定義され、C04・C05・C06・C07・C15 の判定が、結果の列を返す関数と、先頭を返す包みに分かれる。ダンプは包みを使う
  - [x] ダンプの出力、エラーの文言、既存のテストは変わらない（`task test` と、`internal/source` を変えたので `task test:integration`）
  - [x] 新しい関数それぞれに、複数の問題を全部返すことの単体テストがある
- 結果: internal/finding を足し、C04・C05・C06・C07・C15 の判定を、結果の列を返す関数（viewDefinitionFindings、columnVisibilityFindings、nonInnoDBFindings、tableTypeFindings、claimFindings）と、先頭を返す包みに分けた。ダンプのエラーの文言は変えていない。

## B-122 [done|P3] `mysqldance check` の骨組みを作る
- 依存: B-121
- 概要: 設計書 13.9 の 2。`check` サブコマンドを足し、接続、C01（版と方言）、C02（TLS）、C14（対象 DB）、表と JSON Lines の出力、終了コード（13.5）を実装する。検査が読み取りだけであること（13.6）のテストを同時に入れる。
- 仕様:
  - 前提: 検査の結果の型は B-121 で足した `Finding`（設計書 13.7）。検査は、ダンプの判定を「結果の列を返す関数」に分けたものを呼ぶ（C01 は `dialectFor`、C02 は `tls.go` の `ValidateSSL` / `tlsConfig`、C14 は `checkNotSystem` / `checkDatabases`）。検査だけの判定を別に書かない。
  - 前提: `check` は `scan` / `scan-k` と同じ形のサブコマンドとして足す（`cmd/mysqldance/scan.go` に倣い、接続フラグは `readFlags`（`readflags.go`）を使う）。標準出力は結果だけで、ログは標準エラー出力。
  - 前提: この項目で足すフラグは `--format table|json` と `--fail-on warn|error`。`--target` / `--no-lock` / `--jobs` / `--no-scan` は、それを使う検査（B-123 以降）と一緒に足す。
  - 前提: C02 は、検査自身の接続の `Ssl_version` / `Ssl_cipher` と `--ssl-mode` の要求の突き合わせと、TLS のハンドシェイクの失敗の診断まで。`tls_version` の下限の検査は B-082 の結果を待つので入れない。
  - 前提: `START TRANSACTION READ ONLY` が 5.6 と MariaDB で通るかは着手時に実機で確かめる。通らない版では、そのトランザクションを省き、文の許可リストと記録のテスト（13.6 の 1 と 3）で保証する。結果を設計書 13.6 に書く。
- 受け入れ条件:
  - [x] `mysqldance check [flags] DB...` が C01、C02、C14 の結果を、表（既定）と JSON Lines で出す
  - [x] 終了コードが 13.5 のとおりになる
  - [x] 検査が 13.6 の許可した文だけを実行し、ロックを取らないことを、文の記録で確かめるテストがある
  - [x] 既存の `mysqldance [flags] -o DIR DB...` の使い方は変わらない
  - [x] README に `check` の節を足す
- 結果: check サブコマンドの骨組み（C01、C02、C14、表と JSON Lines、終了コード）を internal/source の Inspect と internal/checkrun に実装した。START TRANSACTION READ ONLY は 5.6.51、5.7.44、8.0、8.4、MariaDB 10.11 と 11.4 の全部で通ることを実機で確かめた（設計書 13.6）。

## B-125 [done|P3] `--latin1-as-utf8` の指定の解析と検証を実装する
- 概要: 設計書 14 節の実装の 1 つ目（14.7 の 1）。`--latin1-as-utf8 DB.TABLE.COLUMN`（`*` を含む形は 14.3 のとおり）を解析し、一致する列がない指定と、`latin1` 以外の列への指定をエラーにする。この項目では値の読み方は変えないので、フラグは利用者に見せない（ヘルプと README に出すのは B-126）。
- 仕様:
  - 決定: 表名や列名に `.` を含むものは、最初の実装では指定できない。README の該当節と設計書 14.3 に、できないことを書く。分け方は `--exclude-table` と同じ規則（`mask.SplitKey`: DB 名は最初の `.` まで、列名は最後の `.` から後ろ、表名は残り）に揃える。
  - 前提: フラグは登録するが、ヘルプ（`cmd/mysqldance/main.go` の手書きの usage）には出さない。B-126 でヘルプと README に出す。値を読み方に使うのは B-126 で、この項目では解析と照合だけ。
  - 前提: 列への照合は、カタログを読んだあと、出力先に触る前に行う。`latin1`（と別名）の判定は `information_schema.COLUMNS.CHARACTER_SET_NAME` で、B-233 が先に入っていれば `listColumns` の読み方を再利用し、無ければこの項目で足す。
  - 前提: `*` は `latin1` の列を意味するので、`latin1` 以外の列に当たったときは飛ばす。指定が何にも一致しない、`latin1` 以外の列を名指しした、`*` を含む指定で `latin1` の列が 1 つもなかった、はエラー（設計書 14.3）。
- 受け入れ条件:
  - [x] 指定の解析と、列への照合が 14.3 のとおりに動く（単体テスト）
  - [x] 一致する列がない指定、`latin1` 以外の列への指定は、出力先に触る前にエラーになる
  - [x] 指定しない実行の出力は変わらない
  - [x] `--latin1-as-utf8` はヘルプに出ない（README にも書かない。B-126 で出す）
- 結果: 指定の解析と照合を internal/latin1 に実装した。フラグは登録のみで、ヘルプと README には出さない（B-126 で出す）。値の読み方は変えていないので、指定しても出力は変わらず、実行時に警告を 1 行出す（B-126 で外す）。

## B-126 [done|P3] `--latin1-as-utf8` で指定した列をバイト列のまま読んで書く
- 依存: B-125
- 概要: 設計書 14.7 の 2。指定した列を `CAST(col AS BINARY)` で読み、UTF-8 として正しければそのまま文字列として書く。不正な UTF-8 はエラーにする。`--target sqlite` と `postgres` を含む。フラグをヘルプと README に出す。
- 仕様:
  - 決定: `--target mysql` は、B-127（スキーマを `utf8mb4` に書き換える）が入るまで、このフラグとの組み合わせをエラーにする（「`--latin1-as-utf8` with `--target mysql` needs the schema rewrite, which is not implemented yet」の趣旨）。値だけ UTF-8 にして列を `latin1` のままにすると、復元で `?` に化けるため（設計書 14 節。B-127 の概要）。エラーは出力先に触る前に出す。B-127 がこの拒否を外す。
  - 決定: 不正な UTF-8 のエラーは、表・列と、行のキー（`TableInfo.OrderBy` の列の値。キーがなければ、その表の何行目か）を示す。値そのものはメッセージに入れない（`--mask-rules` のエラーと同じ流儀）。
  - 決定: `--mask-rules` は、UTF-8 に読み替えた後の値を受ける（`hash_keep_shape` などは文字単位で動くため）。キーのない表の並び（`appendSortKey`）は読み替えた後のリテラルの文字列順で、フラグの有無で並びが変わりうる（14.6）。
  - 前提: 指定の解決は `internal/dump/dump.go` の `latin1.Resolve(latin1Specs, cat)`（`Run` の中、`snap.MaskCatalog` の直後）が返す `[]latin1.Column`（DB・表・列）。今は `_` に捨てているので、結果を `source.TableInfo` の列（`sqlvalue.Column`）に載せる欄に渡す。`Resolve` は、出力されない表（ビュー、除外、`--no-data-table`、生成列）を数えないので、読む列とずれない。
  - 前提: 読み出しの SQL は `internal/source/rows.go` の `selectList` で組む。指定した列は `CAST(col AS BINARY)` を選ぶ（`NULL` は `NULL`）。B-233 の `hasUnassignedCodes` の列（`latin1` は一覧に無い）とは重ならない。`eachRowOf` の、値を作る所で `utf8.Valid` を調べ、`sqlvalue.NewValue` には元の列の型名と、UTF-8 のバイト列を渡す。
  - 前提: B-125 が足した警告（`dump.go` の「`--latin1-as-utf8` only checks its specs in this version」）と、その確認のテストを外す。
  - 前提: フラグの説明は `cmd/mysqldance/main.go` の手書きの usage に足す（`help_test.go` が、全フラグがヘルプにあることを確かめる）。
  - 前提: 統合テストは `task test:integration`（MySQL 8.0 / 8.4）。設計書 14.2 の表（id 1 から 8）を入れる DB の作り方は 14.2 にある。5.7 / 5.6 / MariaDB は、`task test:integration:mariadb` / `mysql57` / `mysql56` で通るかを確かめ、通らない版は README の「Compatibility」を変えずに、設計書 14.8 に書く（「Tested」にしない）。
- 受け入れ条件:
  - [x] 14.2 の表（id 1 から 8）を入れた DB の統合テストで、`--target sqlite` と `postgres` の出力に、指定した列の値が UTF-8 の文字として出る（`postgres` は `task test:integration:postgres`）
  - [x] 不正な UTF-8 の値は、表・列・行のキーを示すエラー（値は含まない）になり、出力先は変わらない
  - [x] `--target mysql` と組み合わせるとエラーになり、出力先に触らない
  - [x] 出力が決定的で、並び順と `INSERT` の区切りの扱いが 14.6 のとおりである（指定しない実行の出力は変わらない）
  - [x] README にフラグと、サーバー側の直し方の表（14.2）を書き、ヘルプにフラグが出る
- 結果: MySQL 8.0 / 8.4 と PostgreSQL 14〜18 で確認。5.7.44 / 5.6.51 / MariaDB 10.11 は全スイートを流したが、このフラグと関係のない既存テストが落ちたので「Tested」にしない（設計書 14.8）。--mask-rules を付けた実行と、キーが latin1 の列のとき、行は「row N」で示す。

## B-127 [done|P3] `--latin1-as-utf8` で `--target mysql` のスキーマを `utf8mb4` に書き換える
- 依存: B-126
- 概要: 設計書 14.7 の 3。値を UTF-8 として書くなら、列の宣言も `utf8mb4` にしないと復元で `?` に化ける（14 節の結果）。指定した列の文字セットと照合順序を 14.5 の対応表で書き換える。
- 仕様:
  - 決定: 書き換えに対応するのは MySQL 8.0 / 8.4 だけ。ほかの版（5.7 / 5.6 / MariaDB / TiDB、8.1〜8.3、9.x）で `--latin1-as-utf8` と `--target mysql` を組むとエラーにする（`SHOW CREATE TABLE` の列の書式を確かめていない版を黙って通さない。設計書 14.8）。ほかの版への対応は、必要が出てから別項目にする。エラーは出力先に触る前に出す。
  - 決定: 対応表は設計書 14.5 のとおり。`latin1_swedish_ci` と `latin1_general_ci` は `utf8mb4_general_ci`、`latin1_bin` は `utf8mb4_bin`、それ以外の `latin1` の照合順序はエラー（表・列・照合順序を示す）。テーブルの `DEFAULT CHARSET=latin1` は変えない。
  - 決定: 指定した列の `DEFAULT` / `COMMENT` / `ENUM`・`SET` のメンバーに非 ASCII があればエラー（`information_schema.COLUMNS` の `COLUMN_DEFAULT` / `COLUMN_COMMENT` / `COLUMN_TYPE` で検出。表・列を示し、値は含めない）。付け替える実装は積まない。
  - 決定: `SHOW CREATE TABLE` の列の行に句がなくても（引き継いだ列）、`information_schema.COLUMNS` の `COLLATION_NAME` を根拠に `utf8mb4` の句を足す。列の行は `` `列名` `` + 空白 + `COLUMN_TYPE` で始まるものとし、その直後が `CHARACTER SET latin1 COLLATE x`、`COLLATE x`、どちらでもない（句なし）のどれでも、`CHARACTER SET utf8mb4 COLLATE <対応する照合順序>` にする（`COLLATE` は常に書く。8.0 以降の `utf8mb4` の既定は `utf8mb4_0900_ai_ci`）。先頭が一致しない、行の `x` が `COLLATION_NAME` と違う、ほかの形の文字セット・照合順序の句がある場合は、エラーにする。型の後ろ（`DEFAULT`、`COMMENT` など）の文字列は書き換えない。
  - 決定: 書き換える列を、直接または別の生成列を通して参照する `latin1` の生成列があれば、出力先に触る前にエラーにする（復元で値が警告だけで変わる。設計書 14.8）。参照は `information_schema.COLUMNS.GENERATION_EXPRESSION` の中の `` `列名` `` の検索で判定する（誤検出はエラーになるだけ）。
  - 決定: 外部キーの対応する列の組のうち、片側だけが書き換わるものがあれば、出力先に触る前にエラーにする（制約名と両側の列を示す）。子の列を書き換えるのに参照先の表がダンプに含まれない（別の DB、除外した表）場合もエラー。子の表を除外した場合は、その外部キーは出力されないので対象外。`--no-data` の表の列は指定の対象でないので、その表と外部キーでつながる列は書き換えられない。
  - 前提: 拒否は 2 か所にある。`cmd/mysqldance/main.go` のフラグ検査（「`--latin1-as-utf8` with `--target mysql` needs the schema rewrite」）と `internal/dump/dump.go` の `Run`（同じ文言）。前者は版を知らないので外し、版の判定は `Run` の中、`source.Open` の後で `prepareOutDir` の前に置く。`internal/source/dialect.go` の `dialectFor` は 8 以上の全部を `mysql8` にするので、8.0 / 8.4 の判定は版の番号まで見る。サーバーの種類と版の分岐は `internal/source` に置き、`Snapshot` のメソッドで公開する。それぞれのテスト（`TestParseArgsLatin1AsUTF8WithMySQLTargetIsAUsageError`、`TestLatin1AsUTF8WithMySQLTargetIsRefused`）と、`dump.go` の `Latin1AsUTF8` のコメント、`main.go` のヘルプも直す。
  - 前提: 指定の解決は `internal/dump/dump.go` の `latin1.Resolve(latin1Specs, cat)` が返す `[]latin1.Column`。列の書き換えは `internal/schemafile` に置き、`internal/writer/mysql.go` の `WriteSchema` から呼ぶ。渡すのは `writer.Schema` の専用のフィールドにする（`TableInfo.Columns` に印を付けると `--target sqlite` / `postgres` のスキーマが変わりうる。この 2 つは変えない）。
  - 前提: 照合順序、非 ASCII、生成列、外部キーの検査は、`MaskCatalog` のカタログ（`CatalogColumn.Collation` / `Generated`、`CatalogTable.ForeignKeys`）を使い、`Run` の `prepareOutDir` の前に行う。`COLUMN_COMMENT` と `GENERATION_EXPRESSION` は今のクエリにないので、`dialect.defColumns` を広げず、専用のクエリを足す。
  - 前提: 書き換えは列の定義と指定だけで決まり、データに依存しない（設計書 14.6）。指定のないとき、出力は 1 バイトも変わらない。
  - 前提: 統合テストは `task test:integration`（8.0 / 8.4）。`internal/dump/latin1_test.go` の `latin1UTF8Fixture` の値（設計書 14.2 の表から、UTF-8 として不正な id 4、6、7 を除いたもの）を、句なし・`COLLATE` だけ・句ありの 3 つの形の列に入れる。復元先は `MYSQLDANCE_TEST_RESTORE_DSN` があればそのサーバー、なければ読み元と同じサーバー。`Taskfile.yml` の `test:integration` の 8.0 の実行に `RESTORE_IMAGE: "mysql:8.4"` を足して、8.0 のダンプを 8.4 に復元する。
  - 前提: 方言を変えるので、`task test:integration:mariadb` / `mysql57` / `mysql56` も流す。このフラグと関係ない既存の失敗（設計書 14.8）は、そのまま報告する。
- 受け入れ条件:
  - [x] 8.0 / 8.4 で、指定した列の宣言が、3 つの形（句なし、`COLLATE` だけ、`CHARACTER SET latin1 COLLATE x`）のどれでも、14.5 の対応表のとおりに書き換わる。対応表にない `latin1` の照合順序はエラー
  - [x] `DEFAULT` / `COMMENT` / `ENUM` / `SET` に非 ASCII がある列は、エラーになる（出力先は変わらない）
  - [x] 書き換える列を直接または別の生成列を通して参照する `latin1` の生成列があると、エラーになる（出力先は変わらない）
  - [x] 片側の列だけが書き換わる外部キーと、書き換える子の列の参照先がダンプに含まれない外部キーは、エラーになる（出力先は変わらない）。両側を指定すると、ダンプして復元できる
  - [x] 8.0 / 8.4 以外（5.7 / 5.6 / MariaDB / TiDB、8.1〜8.3、9.x）で、このフラグと `--target mysql` の組み合わせは、出力先に触る前にエラーになる（単体テスト）
  - [x] 8.0 / 8.4 の統合テストで、ダンプして 8.4 に復元した指定の列の値（`HEX`）と照合順序（`information_schema`）が正しく、指定していない `latin1` の列はバイト単位で元のまま
  - [x] 指定のないとき、出力は 1 バイトも変わらない。`--target sqlite` / `postgres` のスキーマも変わらない
  - [x] B-126 が入れた「`--target mysql` との組み合わせはエラー」を、`main.go` と `Run` の両方で外す（版の判定に置き換える）
  - [x] README（「The output」の節と `--latin1-as-utf8` の行。照合順序の対応、一意キーの一致の規則と `VARCHAR` の長さの上限が変わりうること、生成列と外部キーのエラー、対応する版）と設計書 14.5 / 14.8 を更新する
- 結果: MySQL 8.0 / 8.4 の統合テスト（8.0 のダンプを 8.4 に復元、8.4 は同じサーバーに復元）で確かめた。それ以外の版は単体テストと MariaDB 10.11 / 11.4 の統合テストで拒否を確かめた。

## B-129 [done|P3] 差分の要約のための、行の比較の部品を作る
- 概要: `--summary`（設計書 15 節）の実装の 1 つ目（15.7 の 1）。2 本の行の流れを比べて、追加と削除の数と `exact` を返す、DB に触れないパッケージを足す。行末の `,` / `;` の正規化と、窓つきの同時走査（15.4）を含む。
- 仕様:
  - 前提: 新しいパッケージ `internal/summary`。DB・ファイルシステムに触れず、2 つの `io.Reader` を受け取って、追加数・削除数・`exact` を返す。
  - 前提: 窓は設計書 15.4 の既定（65,536 行から始め、上限 1,000,000 行まで倍にする）。行ごとに保持するのは FNV-1a 64 ビットのハッシュと長さだけ。行の読み出しは `bufio.Scanner` の行の長さの上限に頼らず、数 MB の行を扱える形にする。
  - 前提: ファイル単位の「速い道」（サイズとバイト列が同じなら `unchanged`）は B-131 で入れる。この項目は 2 本の行の流れの比較だけ。
- 受け入れ条件:
  - [x] 行末の `,` / `;` を除いて比べ、15.2 の模擬（本物の `datafile.Stream` の出力）で +2 −2 になる
  - [x] 窓を超えたときは `exact: false` を返し、メモリが入力の大きさによらない
  - [x] 長い行（数 MB）、空の流れ、片方だけの流れのテストがある
- 結果: internal/summary に Compare を追加（Rows / Lines、窓つきの同時走査、exact）。

## B-130 [done|P3] 差分の要約のために、前回のファイルを単位に振り分ける
- 概要: 設計書 15.7 の 2。`naming` に、ファイル名からテーブル名と部品の番号を取り出す関数を足し、前回の出力ディレクトリのファイルを単位（`schema` / `data` / `triggers` など。15.2）に振り分ける。対象のファイルは `removeStale` と同じ `ownedEntries` で決める。
- 仕様:
  - 前提: ファイル名からテーブル名と部品の番号を取り出す関数は `internal/naming` に足す。単位への振り分けは `internal/dump` の `ownedEntries`（`dump.go`）が返す名前から作り、`removeStale` が消す・残すファイルと同じ集合を対象にする。
  - 前提: 単位は設計書 15.2 のとおり（`schema` / `data` / `triggers` など）。この項目では比較はしない（B-131）。
- 受け入れ条件:
  - [x] ファイル名からテーブル名と番号を取り出す関数が、短縮された名前と分割された名前を扱う（単体テスト）
  - [x] 「要約に出るファイル」と「commit が変えるファイル」が一致することをテストで確かめる
  - [x] ダンプの出力は変わらない
- 結果: ParseFile を internal/naming に、ownedUnits を internal/dump に足した。routines / views / events のファイルも IsOwned の対象なので、設計書 15.2 の表の 4 つに加えて単位にした。名前が ParseFile で分解できない所有ファイルは、1 ファイルだけの単位（kindUnparsed）として残す。

## B-131 [done|P3] 差分の要約を `dump.Run` に組み込む
- 依存: B-129, B-130
- 概要: 設計書 15.7 の 3。全ファイルを書き終えた後、commit の前に、前回のファイルを読み取りだけで比べる。結果は `Options` のコールバックで返す。比較の失敗は commit の前の失敗として扱う（15.6）。
- 仕様:
  - 決定: 結果は `Options` のコールバック `Summary func(Summary)` で返す（`Run` の戻り値は変えない。設計書 15.7 の 3 の「穏当」な方）。`nil` なら比較しない。`Summary` と、単位ごとの結果（DB、種類、表名、状態、追加・削除の行数、`exact`、前後のファイル数）の型は `internal/dump` に置く。CLI の表示（`--summary`）は B-132。
  - 決定: 単位は B-130 の `ownedUnits`（`internal/dump/units.go`）が返す `fileUnit`。結果の並びは設計書 15.2 の最後のとおり（DB 名、単位の種類、表名の順。`--jobs` と `opt.DBs` の順によらない）。
  - 決定: 状態は設計書 15.2 のとおり。前回に無く今回ある単位は `added`（行数は今回の一時ファイルを数える）、前回にあり今回無い単位は `removed`（行数は前回のファイルを読んで数える）。両方にあり、全ファイルのサイズとバイト列が同じなら `unchanged`（行の突き合わせを省く。15.4 の「速い道」）、それ以外は `internal/summary` の `Compare` で比べて `changed`。`data` の単位は行（`Rows`）、ほかは行そのまま（`Lines`）で数える。
  - 前提: 比べる場所は `internal/dump/dump.go` の、全 DB の一時ファイルを書き終えた後・commit の前。新しいファイルは `stage`（`st.create` / `st.open` / `setFinal`）が持つ一時パスと最終パスの対応から読み、前回のファイルは最終パスから読む。どちらも読み取りだけで、一時ファイルは新しく作らない（15.6 の 4）。
  - 前提: 比較の失敗（前回のファイルが読めない、I/O エラー、ctx の取り消し）は、`Run` の commit の前の失敗と同じ経路で返し、最終のパスは変わらず、一時ファイルは消える（README の「Failure handling」の 2 つ目）。要約を求めない実行（`Summary == nil`）は比較の経路に入らず、前回のファイルを開かない。
  - 前提: コールバックは、commit と古いファイルの削除（`removeStale`）が成功した後にだけ呼ぶ。commit が途中で失敗したら呼ばない（15.6 の 3）。
  - 前提: 前回のディレクトリが空、または存在しないとき（初回）は、全部が `added`。`ownedEntries` が見ない名前のファイルは数えない（B-130 のテストが、要約に出るファイルと commit が変えるファイルの一致を確かめている）。
- 受け入れ条件:
  - [x] 要約を求めた実行で、単位ごとの状態（added / removed / changed / unchanged）と行数が返り、並びが設計書 15.2 のとおりで `--jobs` によらない
  - [x] 比較が失敗すると、前回のダンプが残り、一時ファイルが消え、コールバックは呼ばれない
  - [x] 要約を求めない実行は、前回のファイルを読まず、出力も所要時間も変わらない
  - [x] 結果は commit が成功した後にだけ渡される
  - [x] 初回（出力ディレクトリが無い・空）は全部が `added` になり、`--rows-per-file` で部品の数だけが変わったテーブルは、`changed`（追加 0・削除 0、前後のファイル数が違う）になる（設計書 15.2 の単位の考え方）
- 結果: 結果は Options.Summary のコールバックで返す。比較は commit の前に読み取りだけで行い、コールバックは commit と removeStale の後（進捗バーを止めた後）に呼ぶ。部品は 1 つずつ開く（chainReader）。

## B-132 [done|P3] `--summary` と `--summary-format` を足す
- 依存: B-131
- 概要: 設計書 15.7 の 4。`--summary`（既定は出さない）で、人が読む表を標準出力に出す。`--summary-format json` で JSON Lines にする（15.3、15.5）。終了コードは変えない。
- 仕様:
  - 決定: 形式は設計書 15.3 のとおり。表は先頭に合計の 1 行（変更がなくても必ず出す）と、変更のある単位の行。`exact` が偽の数は `>=` を前に付ける。`(N -> M files)` はファイル数が変わった単位だけ。JSON Lines は単位ごとに 1 行と最後に合計 1 行で、時刻や所要時間を入れない。
  - 決定: `--summary-format` だけを渡す、`table` と `json` 以外の値、は使い方のエラー。`--summary` は `check` には付けない。
  - 決定: 終了コードは変えない（差があっても 0）。標準出力に書けなかったとき（パイプの相手が死んだ）は、ダンプの失敗にはせず、標準エラー出力にエラー（出力ディレクトリは新しい状態であることを含める）を出して終了コード 1 にする（設計書 15.6）。
  - 前提: 結果は `internal/dump` の `Options.Summary func(Summary)`（B-131）で受ける。コールバックは `Run` の commit と古いファイルの削除が成功した後に呼ばれ、エラーを返せない。書き込みのエラーは `main.go` の側でクロージャに持っておき、`Run` が返った後に終了コードへ反映する。`--summary` なしでは `Options.Summary` を `nil` にする（比較の経路に入らない）。
  - 前提: `UnitSummary` の欄（`DB`、`Kind`、`Table`、`Status`、`Added`、`Removed`、`Exact`、`FilesBefore`、`FilesAfter`）は `internal/dump/summary.go`。`Kind` を JSON の `unit`（`data` など）に、データの単位を `unit_of: rows`、それ以外を `lines` に写す。表のテーブル名は `Table` の綴り（エスケープ・短縮後）のまま出す。
  - 前提: フラグの説明は `cmd/mysqldance/main.go` の手書きの usage に足す（`help_test.go` が全フラグがヘルプにあることを確かめる）。
- 受け入れ条件:
  - [x] `--summary` で 15.3 の表が標準出力に出て、`--summary-format json` で JSON Lines になる。`--summary-format` だけの指定と、不正な値は使い方のエラー
  - [x] 変更のない実行でも合計の行が出る。`exact` が偽の数に `>=` が付く
  - [x] 失敗した実行（commit の前の失敗を含む）では要約が出ない
  - [x] 付けない実行では、標準出力に何も出ない
  - [x] 標準出力への書き込みの失敗は、標準エラー出力にエラーを出して終了コード 1 にし、出力ディレクトリは新しい状態のまま（単体テスト）
  - [x] README の使い方と「Failure handling」を更新し、`--version` 以外で標準出力を使うことを書く
- 結果: `--summary` と `--summary-format` を `cmd/mysqldance` に足した。表と JSON Lines の整形は `cmd/mysqldance/summary.go`。標準出力に書けなかったときは `summary not written` を標準エラー出力に出して終了コード 1。

## B-133 [done|P3] `--defaults-file` で接続情報を読めるようにする
- 概要: 設計書 7 節は「接続情報の受け渡しは mysqldump に倣う」とするが、今は `--password-file` と `MYSQL_PWD` だけで、`~/.my.cnf` を使う運用に合わない。`--defaults-file FILE` を足し、`[client]` と `[mysqldance]` の節の `host` / `port` / `user` / `password` / `socket` を読む。コマンドラインのフラグが優先する。指定しないときに `~/.my.cnf` を自動で読むことはしない（実行する環境で出力が変わらないようにする）。
- 仕様:
  - 決定: パスワードの優先順位は `--password-file` > `MYSQL_PWD` > `--defaults-file` の `password`。`host` / `port` / `user` / `socket` は、コマンドラインに明示したフラグ（`fs.Visit` で分かる）が設定ファイルの値より優先する。
  - 決定: 接続フラグ（`cmd/mysqldance/readflags.go` の `readFlags`）を持つ全サブコマンド（ダンプ本体、`scan`、`scan-k`、将来の `check`）で使える。パスワードの読み取り（`scank.go` の関数）に、設定ファイルの値を最後の候補として足す。
  - 前提: 書式は MySQL の option file の部分集合: `[group]`、`key = value`、`#` と `;` の行頭の注釈、値を `"` / `'` で囲む形。`[client]` の後に `[mysqldance]` を読み、後の節が優先する。読まない節とキーは無視する。`!include` / `!includedir` は読まずに無視する。キーの `-` と `_` は同じとして扱う。
  - 前提: `~/.my.cnf` は自動で読まない（指定したファイルだけ）。
- 受け入れ条件:
  - [x] `--defaults-file` の `[client]` と `[mysqldance]` の `host` / `port` / `user` / `password` / `socket` が使われ、後の節とフラグが優先する
  - [x] 読めないファイル、書式の誤りはエラーになる。対応しないキーは無視する（mysql クライアント用の設定と共用できるようにする）
  - [x] group / others が読めるファイルは、`--password-file` と同じ警告になる。パスワードはログに出ない
  - [x] `--password-file`、`MYSQL_PWD` との優先順位を README に書く（`--password-file` > `MYSQL_PWD` > 設定ファイル）
  - [x] ダンプ本体、`scan`、`scan-k` のどれでも `--defaults-file` が使える
- 結果: --defaults-file を追加。[client] と [mysqldance] の host/port/user/password/socket を読む。ダンプ本体と scan・scan-k・check で使える

## B-134 [done|P3] フラグを DB 名の後ろにも書けるようにする
- 概要: Go の標準の `flag` は最初の位置引数で解析を止めるので、`mysqldance -o out db --jobs 4` の `--jobs` は DB 名として扱われ、「DB が見つからない」という分かりにくいエラーになる（README の Limitations にある制限）。位置引数とフラグを混ぜて書けるようにする。`--` の後は全て DB 名として扱う。
- 仕様:
  - 決定: 接続フラグを持つ全サブコマンド（ダンプ本体、`scan`、`scan-k`、将来の `check`）で、フラグと位置引数を混ぜて書ける。共通の解析の部品（`cmd/mysqldance`）にして、各サブコマンドの `FlagSet` を渡す。
  - 前提: 解析は `fs.Parse` を、位置引数を 1 つ取り出すたびに繰り返す形にする。`--` が来たら、残りは全て位置引数（`-` で始まっても）。`-` だけの引数は位置引数。`fs.Parse` は `--` を取り除くので、取り除かれたかは `fs.Args()` の長さで見分ける。
  - 前提: 同じフラグを繰り返したときと、`-h` / `--help` の動作は、今のまま（最後の値が勝つ。ヘルプは終了コード 0）。
- 受け入れ条件:
  - [x] フラグを DB 名の前・間・後ろのどこに書いても同じ結果になる
  - [x] `--` の後の引数は、`-` で始まっていても DB 名になる
  - [x] 今の書き方（フラグが先）の解釈は変わらない
  - [x] ダンプ本体、`scan`、`scan-k` のどれでも同じ書き方ができる
  - [x] README の Usage と Limitations、ヘルプの文を更新する
- 結果: cmd/mysqldance の interspersed.go の parseInterspersed を、ダンプ本体・scan・scan-k・check から呼ぶ。

## B-135 [done|P3] MySQL 9.x の 8.4 との差異を調べる
- 概要: README の互換性の表で、MySQL 9.x は Unverified である。9.x には `VECTOR` 型があり、`sqlvalue.Literal` の型の一覧にないので、バイナリの値が文字列リテラルとして書かれるはずである（未確認）。現行の 9.x で、今のバイナリの挙動と 8.4 との差を実機で確かめ、設計書に記録する。コードは変えない。対応の実装は、結果を見てから別項目にする（B-039 の 5.7 と同じ流れ）。
- 前提: 検証は Docker の `mysql:9`（公式イメージ）で行う。
- 仕様:
  - 前提: 検証は Docker の `mysql:9` で行い、確かめた版（`SELECT VERSION()` の値）とイメージの digest を設計書 11 節に書く。タグは動くので、版が変われば結果が変わりうることも書く。
  - 前提: コードは変えない。README の互換性の表は、テストか設計書 11 節の記録の裏が取れた範囲だけ「Tested」にする。この項目の結果で 9.x の行を変えるかは、記録を書いた後に判断する。
- 受け入れ条件:
  - [x] 現行の 9.x で、`dialect` の全クエリの結果と `SHOW CREATE` の書式を 8.4 と比べる
  - [x] 既存の統合テストを 9.x に対して実行し、失敗するテストを記録する
  - [x] `VECTOR` 型の列を、ダンプして復元したときの値の一致を確かめる（`--target mysql`。`sqlite` / `postgres` ではどう失敗するかも記録する）
  - [x] 結果と、対応する場合の方針を設計書 11 節に書く
- 結果: MySQL 9.7.4 では VECTOR 型の列だけが往復できない（復元が ERROR 6136）。それ以外は 8.4 と同じで、既存の統合テストも通った。結果は設計書 11 節。対応は B-242。

## B-136 [done|P3] MySQL 向けのデータファイルをトランザクションで包む効果を測る
- 概要: PostgreSQL と SQLite 向けのデータファイルは `BEGIN` / `COMMIT` で包むが、MySQL 向けは包まないので、復元では `INSERT` 1 文ごとに commit される。包むと復元が速くなる可能性があるが、全データファイルの内容が変わる（初回に全ファイルの差分が出る）。効果を実機で測り、包む場合の形（`SET autocommit=0` と `COMMIT`、または `START TRANSACTION`）と、非 InnoDB の表・途中で失敗したときの挙動を設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 前提: 測定は `scripts/sample-big` のデータ（B-055）を使う。
- 仕様:
  - 前提: 測定は `task sample:big`（`Taskfile.yml`、`scripts/sample-big/big.sql`。行数は `ROWS` で指定する）で作った 100 万行の表を、`--target mysql` でダンプしたファイルで行う。「包んだ形」は、データファイルの先頭と末尾を手で書き換えて作る（コードは変えない）。
  - 前提: 復元の時間は、同じ MySQL 8.4 のコンテナで、空の DB に対して各 3 回測り、中央値と最小・最大を設計書に書く。
- 受け入れ条件:
  - [x] 8.4 で、100 万行の表の復元時間を、今の形と、包んだ形（手で書き換えたファイル）で測って記録する（`innodb_flush_log_at_trx_commit` の既定値で）
  - [x] `docker-entrypoint-initdb.d` と `mysql` クライアントの両方で、包んだ形が復元できることを確かめる
  - [x] 途中の文が失敗したときに残る行が、今の形とどう違うかを記録する
  - [x] 結果と、採る場合の形を設計書に書く
- 結果: 設計書 22 節。8.4.13 で、100 万行の復元が 8.10 s から 2.92 s（中央値、各 3 回）になることを確かめた。`START TRANSACTION;` と `COMMIT;` で包む形を採る。実装は別項目。

## B-137 [done|P3] `--jobs` で、大きいテーブルから先に読む
- 概要: `writeTables` はテーブルを名前順に読み手へ割り当てる。名前順の最後に巨大なテーブルがあると、他の読み手が先に終わり、最後は 1 本で読むことになる。`TABLE_ROWS` の推定行数の降順（同数は名前順）で割り当てる。出力ファイルの内容と、警告・検査の順序は変えない（検査は今もテーブル順に行う）。
- 仕様:
  - 前提: 読む順は `writeTables`（`internal/dump/dump.go`）が読み手へ割り当てる順で、`source.TableInfo.ApproxRows` の降順、同数は名前順（安定させる）。割り当ての順だけを変え、ファイルの内容、警告と検査の順序は今のまま（名前順）。
  - 前提: `ApproxRows` は `TABLE_ROWS` の推定値で、InnoDB では大きくずれうる。ずれても出力は変わらず、読む順が最適でないだけである。
- 受け入れ条件:
  - [x] 読み始める順が、推定行数の降順になる（単体テスト）
  - [x] 出力が `--jobs 1` とバイト単位で一致する（既存の決定性のテストが通る）
  - [x] `--jobs 1` の動作は変わらない
  - [x] README の「Parallel reads」に、読む順を書く
- 結果: 読む順は推定行数の降順（同数は名前順、NoData の表は 0 行として数える）。--jobs 1 は表の順のまま。MySQL 8.0 / 8.4 の統合テストで、出力が --jobs 1 と一致することを確認した。

## B-138 [done|P2] 同じ出力先への並行実行を、出力ディレクトリのロックで拒否する
- 概要: 却下した指摘 R-012 の見直し。一時ファイルの名前は実行ごとに `.mysqldance-0001.tmp` から振り直され、開始時の `sweepTemps` は他の実行の一時ファイルも消す。実行 B が実行 A の一時ファイルを消して同じ名前で作り直すと、A の `commit` の rename が B の書きかけのファイルを A の最終名に置き、A は終了コード 0 で終わると思われる（コードを読んだ推論で、未再現）。cron の間隔より 1 回のダンプが長引くだけで起きる。出力ディレクトリに排他ロック（プロセスが終われば OS が解放する勧告ロック。Unix は `flock`、Windows は `LockFileEx`）を取り、取れなければ出力先に触る前にエラーにする。README の「同時に実行しない」は、拒否される旨に書き換える。
- 仕様:
  - ロックのファイルは出力ディレクトリ直下の `.mysqldance.lock`。取れなければ待たず、すぐエラーにする（待つフラグは足さない）。エラーの文言は、出力先が使用中で、別の実行が終わるのを待つよう伝える。
  - ロックは正常終了でも失敗でも解放するが、ファイルは消さない（消す瞬間の競合を避ける）。次の実行は残ったファイルをそのまま開いてロックを取る。KILL でも OS が解放する。
  - 取る順序: `source.Open`（設定と DB の検査）→ `prepareOutDir`（無ければ作る）→ ロック → `sweepTemps`。ロックが要るのでディレクトリは先に作られる。ロックの失敗の前に、出力先の既存のファイルには触らない。
  - ロックは同じプロセスの 2 つの `Run` の間でも効く（テストのため）。
  - 出力先が読み取り専用でロックのファイルを作れないときは、そのエラーで失敗する（今も一時ファイルを作れず失敗する）。
  - 前提: Unix は `syscall.Flock`（`LOCK_EX|LOCK_NB`）、Windows は `golang.org/x/sys/windows` の `LockFileEx`（`go.mod` に間接依存で `golang.org/x/sys` がある。直接依存に昇格する）。ビルドタグで `lock_unix.go` / `lock_windows.go` に分ける。NFS などロックの効かないファイルシステムでの保証はしない（README に書く）。
  - 前提: Git で管理する出力先には `.mysqldance.lock` が未追跡で 1 つ残る。README に、`.gitignore` へ足すよう書く。
- 受け入れ条件:
  - [x] 同じ出力先に 2 つ目の実行を始めると、出力先のファイル（一時ファイルを含む）に触る前に、理由の分かるエラーで終わる（失敗するテストを先に書く）
  - [x] ロックを持つプロセスが KILL で終わっても、次の実行は成功する（残ったロックファイルで止まらない）
  - [x] ロックのためのファイルは `*.sql` でなく、古いファイルの削除と `docker-entrypoint-initdb.d` の対象にならない。出力の `*.sql` は 1 バイトも変わらない
  - [x] linux / darwin / windows でビルドでき、`task check` が通る
  - [x] README の「Failure handling」と、台帳の R-012・R-013 を更新する

## B-139 [done|P2] リポジトリに LICENSE を置く
- 概要: 却下した指摘 R-043 の見直し。リポジトリ直下に LICENSE が無く、README にもライセンスの記述が無いまま、goreleaser がバイナリと `ghcr.io` のイメージを配布している。LICENSE を置き、README に書く。goreleaser の既定の glob は `LICENSE*` をアーカイブに入れる（R-043）。
- 仕様:
  - ライセンスは MIT。LICENSE の Copyright 行は `Copyright (c) 2026 Watanabe AI Takashi`。本文は MIT License の標準の文言（SPDX の `MIT`）のまま、手を加えない。
  - README の末尾に `## License` 節を足し、MIT であることと LICENSE への参照を書く。
  - 前提: `.goreleaser.yaml` の `archives` に `files` の指定は無く、既定の glob（`LICENSE*`）で LICENSE が入る。入らなければ `files` を足す。
  - 前提: コンテナのイメージ（`dockers`）にも LICENSE を入れる必要があるかは、`.goreleaser.yaml` を読んで確かめ、要るなら `extra_files` で足す。
- 受け入れ条件:
  - [x] リポジトリ直下に MIT の LICENSE があり、README にライセンスの節がある
  - [x] `task snapshot` のアーカイブに LICENSE が入っている
  - [x] 台帳の R-043 を更新する

## B-140 [done|P2] 本物の `mysql` クライアントで復元する統合テストを足す
- 概要: 却下した指摘 R-091 の見直し。MySQL 向けの復元のテストは、Go のドライバの複数文の実行と、クライアントを近似した `clientStatements` だけで、`mysql` クライアントでの復元は完了前に手で確かめている。主な用途は `/docker-entrypoint-initdb.d` での復元で、`DELIMITER` を使うトリガー・ルーチン・イベントのファイルは、クライアントを通さないと正しさが決まらない。SQLite には `sqlite3` コマンドを通すテスト（B-069）がある。統合テストのコンテナの中の `mysql` クライアント（`docker exec -i`）にファイルを名前順に流して復元し、元の DB と比べるテストを足す。
- 仕様:
  - 復元先は、統合テストのコンテナ（`test:integration:one` の `{{.NAME}}`、8.0 / 8.4）自身。ダンプのファイルは DB 名を持つ（`CREATE DATABASE IF NOT EXISTS` と `USE`）ので、元の DB を比べ終えた後に `DROP` し、同じ名前で復元して、復元前に控えた定義と行と比べる。
  - テストにコンテナ名を伝える環境変数 `MYSQLDANCE_TEST_CONTAINER` を `Taskfile.yml` の `test:integration:one` が `go test` に渡す。未設定のとき（`task test` など）は skip する。skip のメッセージは、CI の `.github/workflows/integration.yml` が見つける定数（`sqliteCLISkip` と同じ形、例: `mysql client is not available`）にし、CI は skip を失敗にする。
  - 流し方は README の復元の手順と同じ（ファイルを名前順に `docker exec -i <name> mysql -uroot -proot --default-character-set=utf8mb4` へ）。標準エラーに 1 行でも出たら失敗にする。パスワードは `-p` でなく環境変数 `MYSQL_PWD` で渡す（`-p` はクライアントが警告を標準エラーに出す）。
  - 前提: `sqlite_cli_test.go` の `restoreSQLiteCLI` と同じ形のヘルパーを `internal/dump` に置く。`mariadb` / `mysql57` / `mysql56` のタスクは対象外（`test:integration` の 8.0 / 8.4 だけ）。
- 受け入れ条件:
  - [x] テーブル・ビュー・トリガー・ルーチン・イベントを持つ DB を、`mysql` クライアントで復元して、元の DB と定義・行が一致することを確かめる統合テストがある（8.0 / 8.4）
  - [x] `mysql` クライアントを使えない環境では skip し、CI では skip を失敗にする（B-069 の `sqlite3` と同じ扱い）
  - [x] クライアントが標準エラーに出した失敗を、テストが握りつぶさない
  - [x] README の Development 節に、テストに必要なものを書く。台帳の R-091 を更新する

## B-141 [done|P3] MySQL 5.7 でも `show_create_table_verbosity` を固定する
- 概要: 却下した指摘 R-069 の見直し。5.7 はセッションで `show_create_table_verbosity` を固定しないので、5.7.22 以降でグローバルが `ON` のサーバーは `SHOW CREATE TABLE` に `ROW_FORMAT` が入り、同じスキーマでも出力が変わる（決定性の不変条件に反する）。5.7.21 以前は変数がなく `SET` が失敗するので、版を見分けずに外していた。5.7 では `SET` を送り、`Unknown system variable`（エラー 1193）だけを無視する。
- 仕様:
  - 前提: 5.7 の方言（`internal/source/dialect.go` の `session`）に `SET SESSION show_create_table_verbosity = 0` を足し、その文だけ MySQL のエラー 1193（`Unknown system variable`）を無視する。セッションの文を実行する `pinSession`（`connect.go`）に、文ごとに無視するエラー番号を持たせる。他のエラーは失敗のまま。
  - 前提: 5.6 と MariaDB は変数がないので、今までどおり送らない（8.x と同じく、変数がある版だけ送る）。この項目は 5.7 だけ。5.6 の扱いは変えない。
- 受け入れ条件:
  - [x] 5.7.44 で、グローバルの `show_create_table_verbosity` が `ON` でも `OFF` でも、スキーマファイルがバイト単位で一致する統合テストがある（失敗するテストを先に書く）
  - [x] 変数のないサーバーでは、エラー 1193 だけを無視して続行する。他のエラーは失敗にする（単体テスト）
  - [x] 8.x と MariaDB のセッション設定は変わらない
  - [x] README の「MySQL 5.7」節、設計書の C08 の記述、台帳の R-069 を更新する
- 結果: 5.7 でも show_create_table_verbosity を固定し、エラー 1193 だけを無視する。5.7.44 の統合テストで、グローバル ON / OFF のスキーマが一致することを確かめた

## B-142 [done|P3] PostgreSQL 向けの接頭辞インデックスの出力方法を調べる
- 概要: 却下した指摘 R-060 の見直し。`--target postgres` は接頭辞インデックス（`KEY(body(100))`）を列全体のインデックスにして警告する。MySQL は TEXT / BLOB のインデックスに接頭辞が必須なので、該当するインデックスは珍しくない。インデックスはスキーマファイル（データより前）で作るので、btree の行サイズの上限を超える値の `INSERT` で復元が止まると思われる（未再現）。また `UNIQUE KEY(col(100))` は先頭 100 文字の一意性で、列全体の UNIQUE とは制約の意味が違う。実機で確かめ、出力の案（`left(col, n)` の式インデックス、TEXT / BLOB のときは警告して落とす、今のまま）を比べて設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 仕様:
  - 前提: 調べる環境は Docker（`docker version` で確かめ済み）の `postgres:17` と、`task test:integration` と同じ MySQL 8.4。コードは変えない。測定用のスクリプトと SQL は、再現できるように設計書 11 節に載せる（リポジトリには入れない）。
  - 前提: 今の出力は、`internal/writer/postgres.go` の接頭辞インデックスの扱い（警告して列全体のインデックスにする）で確かめる。着手時に `rg 'prefix' internal/writer/postgres*.go` で場所を確かめる。
  - 前提: 値の大きさは、圧縮が効く値（`repeat('a', n)`）と効かない値（乱数の 16 進）の両方を、数百バイトから数 MB まで段階を踏んで入れ、失敗した最小の大きさと、エラーの文言を記録する。TEXT は `utf8mb4`、BLOB 側は PostgreSQL の `bytea` の出力で確かめる。
  - 前提: UNIQUE の比較は、MySQL（`KEY(col(100))` の `UNIQUE`）が、先頭 100 文字が同じ 2 行を拒否し、PostgreSQL の列全体の UNIQUE が受け付ける、という向きを確かめる。逆の向き（MySQL が通し、PostgreSQL が拒む）が起きるかも確かめる。
  - 前提: 式インデックスの案は `left(col, n)`（文字数）と、`bytea` の `substring(col from 1 for n)`（バイト数）。MySQL の接頭辞の長さが、文字列型では文字数、バイナリ型ではバイト数であることを踏まえる。復元（`psql`）できることと、`UNIQUE` を式インデックスで作れること（制約ではなく `CREATE UNIQUE INDEX`）を確かめる。
  - 前提: SQLite 向け（B-036）は、インデックスの大きさに上限がないので影響しない見込み。実機で確かめて設計書に書く。
- 受け入れ条件:
  - [x] PostgreSQL 17 で、接頭辞インデックスのある TEXT 列に長い値（圧縮が効く値と効かない値）を入れた DB を今の出力で復元し、どの大きさから失敗するかを記録する
  - [x] UNIQUE の接頭辞インデックスで、MySQL が拒否して PostgreSQL が受け付ける行（またはその逆）があるかを確かめる
  - [x] 式インデックスの案で、文字数とバイト数の違い（文字列型とバイナリ型）と、復元できることを確かめる
  - [x] 案の比較と採る方針を設計書 11 節に書く。SQLite 向けの同じ扱い（B-036）に影響するかも書く
- 結果: 設計書 11 節に、実機の結果と案を書いた。非 UNIQUE は hash、UNIQUE は式の UNIQUE INDEX。SQLite 向けは変えない。実装は別項目

## B-143 [done|P3] 却下した指摘の台帳の ID の重複と古い理由を直す
- 概要: `docs/review-decisions.md` で、R-103・R-104・R-105・R-188 がそれぞれ 2 つの項目に使われている（R-160 は欠番）。コードのコメントは `R-NNN` で台帳を参照するので、どちらを指すか分からない。後から入った側を最大 ID + 1 から採番し直し、コードと文書の参照を付け直す。あわせて、理由が古くなった R-152（「SQLite と PostgreSQL のライタはビューを出力しない」は B-062 / B-064 で成り立たない。別の DB を読むビューは `internal/writer/sqliteview.go` の `writeViews` が理由つきで落とす）と、それを引く `internal/writer/mysql.go` のコメントを今の挙動に合わせる。挙動は変えない。
- 仕様:
  - 決定: 重複のうち「後から入った側」は、見出しの文言を `git log -S'<見出し>' -- docs/review-decisions.md` で調べて決める（B-069 が足した `sqlite3` コマンドのテストの `R-103`・`R-104`・`R-105` は 2026-11-12 で、B-059 の FLOAT の 3 項目（2026-11-11）より後）。`R-188` は `rg -n '^## R-188 ' docs/review-decisions.md` の 2 つ（`writeSQLiteViews` の存在確認と、SQLite の外部キーの親の判定）で同様に決める。採番し直した項目は、着手時点の最大 ID（今は R-279）の次から、台帳の並びの順に振る。
  - 前提: 参照の洗い出しは `rg -n 'R-(103|104|105|188)\b'` を台帳・`docs/backlog-done.md`・`docs/superpowers/`・`README.md`・コードの全部に対して行う。着手時点でコードの参照は `internal/writer/sqlite.go` の `(review ledger R-188, R-228)` の 1 か所（外部キーの親の「完全一致」の話なので、`SQLite の外部キーの親の判定` の項目を指す）。ほかに台帳の中の相互参照があれば付け直す。判断に迷う参照は、周りの文脈で、どちらの項目の話かを決める。
  - 前提: 台帳の ID の初出に PR 番号を書かない（`B-NNN` のみ。メモリの feedback）。
  - 前提: R-152 の理由は、`internal/writer/sqliteview.go` の `writeViews` が、別の DB を読むビューを理由つきで落とすことと、SQLite / PostgreSQL がビューを出力する（B-062 / B-064）ことを書く。`internal/writer/mysql.go` の 72〜73 行目付近のコメント（「The SQLite and PostgreSQL writers output no views at all (R-152)」）は、今の挙動に直す。コメントを信用せず、`writeViews` と PostgreSQL 側の同じ処理を読んで確かめてから書く。
  - 前提: 確認は `task check`（コメントだけの変更で、出力とテストは変わらない）。
- 受け入れ条件:
  - [x] 台帳の `R-NNN` が全て一意になる。欠番は再利用しない
  - [x] コード・設計書・`BACKLOG.md` の `R-NNN` の参照が、採番し直した後の正しい項目を指す
  - [x] R-152 と `internal/writer/mysql.go` のコメントが、今の挙動を説明している
  - [x] 出力とテストは変わらない
- 結果: R-103・R-104・R-105・R-188 の後から入った側を R-290〜R-293 に採番し直し、R-152 と mysql.go のコメントを今の挙動に直した。

## B-144 [done|P2] 長い文字列キーの `ORDER BY` が `max_sort_length` で切れないよう、セッションで最大に固定する
- 概要: コメントの精査で、`stringKeyTypes` が `max_sort_length`（既定 1024 バイト）を見ていないことが見つかった。MariaDB 10.11 で確かめると、昇順（`dump` が使う向き）は崩れず、降順だけ同値の並びが決まらなかったので、防御として `sessionPrelude` で最大に固定した。
- 再現の確認（impl-backlog、MariaDB 10.11）: 昇順（`dump` が使う向き）は `max_sort_length` が既定の 1024 でも、バイト順のままだった。1100 バイトの共通接頭辞で、`b` と `C` の 2 件、大小文字を混ぜた 300 件、キー以外の列（`TEXT` など）も選ぶ 2000 件のどれも、最大値に上げたときと結果が同じ。同値の並びが決まらないのは降順だけで、`dump` は降順を使わない。概要の「昇順・降順どちらも `C, b`」は、昇順では正しい並び。昇順で崩れる条件は見つからなかった。
- 仕様（ユーザーが決定: 実害は確認できないが、サーバーの既定に依存しないよう、防御として固定する）:
  - `internal/source/dialect.go` の `sessionPrelude` に `SET SESSION max_sort_length = 8388608`（最大値）を足す。`sessionPrelude` は全方言（`mysql8` / `mariadb` / `mysql57`）が共有するので、方言ごとの分岐は作らない。`pinSession` が接続ごとに実行する。
  - 前提: `max_sort_length` は MySQL 5.6 / 5.7 / 8.x と MariaDB 10.11 / 11.4 の全てにある（5.6 では上限も 8388608）。違うサーバーがあれば、統合テストで失敗するので、そのときだけ方言ごとに分ける。
  - 前提: キーの上限は InnoDB で 3072 バイトなので、最大値に固定すれば全バイトで並ぶ。固定による並べ替えのメモリ増は受け入れる。
  - 前提: `ORDER BY` の式（`CAST(k AS BINARY)`）は変えない。
  - 前提: 昇順で崩れる条件が無いので、並びの統合テストは足さない。固定の検査は、`session_test.go` の `TestSessionSettingsPinned`（接続時に `max_sort_length` を小さくしておき、`start` が最大に戻すことを確かめる）と、`dialect_test.go` の方言ごとのセッション文の検査で行う。
- 受け入れ条件:
  - [x] `TestSessionSettingsPinned` と `dialect_test.go` に `max_sort_length` の検査を足し、先に失敗することを確かめる
  - [x] `SET SESSION max_sort_length` が MariaDB 10.11 / 11.4 と MySQL 8.0 / 8.4 / 5.7 / 5.6 で失敗しないことを、統合テストで確かめる（なければ方言ごとに分ける）
  - [x] `stringKeyTypes` のコメントを、実際の挙動（固定している理由と、降順だけで崩れたことの記録）に合わせる

## B-145 [done|P3] 読み出しの失敗後に `rows.Close()` が残りを読み捨てる時間とロックの保持を測る
- 概要: 却下した指摘 R-084 の見直し。`EachRow` は失敗で戻るときに `rows.Close()` が結果の残りを読み捨て、それが終わるまで `eachTable` は他の読み出しを取り消さない。グローバル読み取りロック（非 InnoDB のテーブルがあるとき、または `--jobs` が 2 以上のとき）を持つ間、書き込みエラーや値のエラーの後も、残りの全走査が終わるまでソース側の書き込みが止まる。Ctrl-C は ctx の取り消しで接続が切れるので当たらない。R-084 の「100 万行は数秒」は小さいデータの見積もりで、測っていない。読んだ範囲で `dump` は失敗後に `Snapshot` を再利用せず、「同じ接続が使える」性質を使うのは `TestEachRowStopsOnCallbackError` だけ。大きいテーブルで測り、案（失敗時に接続を捨てる、読み出しだけ取り消す、今のまま）を比べて設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 仕様:
  - 前提: 測る環境は Docker（`docker version` で確かめ済み）の MySQL 8.4 と、`dump.Run` を呼ぶ、リポジトリに入れない測定用のテスト（`Options.Writer` を包んで、N 行目の `Write` で失敗を返す）。コードは変えない。測定の手順は設計書に書く。
  - 前提: 失敗の注入の位置は、全体の 10% と 90% の 2 通り。ロックの保持は、別の接続から `INSERT` を流して、ダンプの失敗から戻るまで、その `INSERT` が待たされる（`FLUSH TABLES WITH READ LOCK` が保たれる）時間で測る。測る条件は、非 InnoDB の表を 1 つ足した場合（`--jobs 1`）と、`--jobs 2` 以上の場合の 2 つ。
  - 前提: 数千万行は 3,000 万行（InnoDB、主キーあり、1 行 100 バイト前後）を目安にする。ディスクの空きが足りないときは、行数を減らして書き、その行数を設計書に明記する。受け入れ条件の「数千万行」を満たせないなら、満たせなかったと書く。
  - 前提: 経路の調査は `internal/dump/dump.go` の `writeTable` / `writeTables` / `eachTable`、`internal/source/` の `EachRow` と `Snapshot.Close` を読み、失敗した `EachRow` の後に、同じ `Snapshot`（`snap` と `snap.Readers()`）で読み出しや `SHOW` を続ける経路があるかを、`rg` と読みで確かめる。コメントを信用せず、実際の呼び出しを確かめる。
  - 前提: 案は 3 つ（失敗時に接続を捨てる、読み出しだけ取り消す、今のまま）。結果を設計書の読み出しの節に書き、`docs/review-decisions.md` の R-084 に、測った値と採る方針を書き足す（新しい項目にしない。初出の書き方に倣い、PR 番号は書かない）。
- 受け入れ条件:
  - [x] 数千万行のテーブルで、書き込みの失敗を注入してから `dump.Run` が戻るまでの時間と、その間ロックが保たれることを記録する
  - [x] `dump` に、失敗した `EachRow` の後で同じ `Snapshot` を使う経路があるかを調べて書く
  - [x] 案の比較と採る方針を設計書に書き、R-084 を見直す
- 結果: 3,000 万行（MySQL 8.4.13）で測定。失敗から Run が戻るまでは最大約 9.6 s、ロックは非 InnoDB のときだけ保たれる。方針は「今のまま」。設計書 23 節、R-084 を更新

## B-146 [done|P3] コメントの言い過ぎと、台帳の根拠が弱い項目を直す
- 概要: コメントを根拠にせずにコードを読み直した結果（B-144 / B-145 のほか）の、挙動を変えない修正。(1) `datafile.Write` と `Stream` のコメントは「行の内容だけで区切りが決まる」と言うが、`MaxInsertBytes` の区切りは累積サイズに依存する。`keyColumns` が生成列のキーで行全体のハッシュに戻ると、非キー列の更新でファイルの境界が動き、`Split` の説明と食い違う。実際の挙動に合わせて書く。(2) `internal/writer/writer.go` の `Schema` の「別の DBMS のライタが構造を必要とするのは別の項目」と、`internal/writer/sqlite.go` の「SQLite で表せないもの」の `views` は、B-062 以降は古い。(3) 台帳の R-087（作成時の文字セットと照合順序を捨てる理由が「環境依存になる」だが、値はオブジェクトごとに保存されていて決定性は損なわない。本体のリテラルの照合順序が変わりうる）と R-062（偽の循環で順序が崩れると復元で `CREATE VIEW` が失敗する）の理由を、実際の影響まで書いて見直す。結論（仕様）は変えない。(4) `checkGroupBy` の冒頭のコメントと README の「確実に拒否される形」は、列だけでできた式（`a + 1`）を拒否する今の挙動と合っていない（方針は B-115）。`WITH ROLLUP` の拒否理由が誤誘導であることも書く。
- 仕様:
  - 挙動・出力・テストは変えない。コメントと `docs/review-decisions.md` と README の説明だけを直す
  - R-152 と `mysql.go` のコメントは B-143 の担当で、ここでは触らない
  - 前提: 台帳の R-087 / R-062 は却下のまま、理由に影響を足し、再出の欄を更新する
- 受け入れ条件:
  - [x] 上の (1)〜(4) のコメントと説明が、コードの実際の挙動と一致する
  - [x] R-087 と R-062 の理由に、影響（照合順序の変化、復元の失敗）が書かれている
  - [x] `task check` が通る。出力は変わらない

## B-147 [done|P3] `--target sqlite` で CHECK 制約を出力する
- 概要: 今は CHECK 制約を出さず、制約ごとに警告している。ビューの許可リスト（`--target sqlite` の節）と同じ方式で式を検査し、通る式の制約を `CREATE TABLE` の中に `CONSTRAINT 名 CHECK (式)` で出す。通らない式（MySQL 固有の関数など）は、今の警告のままにする。結果が MySQL と変わりうる式（文字列の比較など）には、ビューと同様に警告を付ける。
- 仕様:
  - 決定: 式は `information_schema.CHECK_CONSTRAINTS.CHECK_CLAUSE` から読む（MySQL 8.0.16 以降と MariaDB 10.2 以降。5.7 / 5.6 には CHECK がない）。MySQL は列に書いた CHECK もテーブルの CHECK も同じ形で返すので、出力は全部テーブルの制約 `CONSTRAINT 名 CHECK (式)` にする（1 列だけを見る制約なら意味は同じ）。`TABLE_CONSTRAINTS.ENFORCED = 'NO'`（`NOT ENFORCED`）の制約は出さず、理由つきで警告する。
  - 決定: 式の検査と変換は、ビューの許可リストの字句解析（`internal/writer/sqliteview.go` の `lexView` と `viewConv`）を使い回す。式だけを渡せる口を足すか、`SELECT <式>` に包んで通して式の部分を取り出すかは実装で決める。許可リストを通らない式は出さず、「CHECK constraint X is not output: <理由>」の形で警告する（今の警告の文言を理由つきにする）。MySQL と結果が変わりうる式は出したうえで、ビューと同じ形の注意（`caution`）を警告に付ける。
  - 前提: 今の読み出しは `internal/source/dialect.go` の `defChecks`（`TABLE_NAME, CONSTRAINT_NAME`）と `internal/source/def.go` の `defChecks` で、`TableDef.Checks` は名前だけ。式と `ENFORCED` を載せる形に広げる（名前の昇順は保つ）。MariaDB は `ENFORCED` の欄が無いので、方言ごとの問い合わせにする。`--target mysql` の出力は変えない。
  - 前提: 書く場所は `internal/writer/sqlite.go` の `for _, c := range def.Checks`（今は警告だけ）の近くと、`CREATE TABLE` を組む所。制約名は `sqlvalue.QuoteIdent` で引用し、SQLite の制約名の衝突（同じ表の中）はエラーにする。
  - 前提: 統合テストは `task test:integration`（MySQL 8.0 / 8.4）と `task test:integration:mariadb`。出力を `sqlite3`（既存の `compareSQLiteRows` と同じ流れ）で読み込み、制約に反する `INSERT` が失敗することを確かめる。5.7 / 5.6 は CHECK がないので、出力が変わらないことだけを確かめる。
- 受け入れ条件:
  - [x] 許可リストを通る式の CHECK 制約（列とテーブルの両方）が `CREATE TABLE` に出る
  - [x] 許可リストを通らない式は出さず、理由を警告に書く
  - [x] MySQL 8.0 と MariaDB の出力を SQLite で読み込み、制約に反する行の挿入が失敗する統合テストがある
  - [x] README の SQLite の節（出力しないものの一覧を含む）を更新する
- 結果: MySQL 8.0 / 8.4 と MariaDB 10.11 の統合テスト（TestSQLiteChecks）で確かめた。式は CHECK_CLAUSE から読み、MySQL は引用符を二重にエスケープして返すので戻している。DECIMAL などの TEXT 列、BLOB 列、TRUE / FALSE を使う式は出さない。_ci 列と ENUM / SET の比較は B-253。

## B-148 [done|P3] `--target postgres` で CHECK 制約を出力する
- 依存: B-147
- 概要: 今は CHECK 制約を出さず、制約ごとに警告している。ビューの許可リスト（`--target postgres` の節）と同じ方式で式を検査し、通る式の制約を `<db>.90-constraints.sql` に `ALTER TABLE ... ADD CONSTRAINT 名 CHECK (式)` で出す（データの後に張るので、既存の行が制約に合わないと失敗する）。通らない式は今の警告のままにする。`TINYINT(1)` を数値として使う式など、PostgreSQL が拒む形は出さない。
- 仕様:
  - 決定: 式の読み出し（`CHECK_CLAUSE`、`ENFORCED`、`TableDef.Checks` の形）と、列・テーブルを全部テーブルの制約として出す規則は B-147 のとおり。この項目は B-147 の読み出しを使い、PostgreSQL 向けの変換と書き出しだけを足す。`NOT ENFORCED` の制約は出さず警告する。
  - 決定: 式の変換は、ビューの許可リストの PostgreSQL 向け（`internal/writer/sqliteview.go` の `convertView` と `pgViewEnv`）を使い回す。`TINYINT(1)` の列を数値として扱う式（`pgViewEnv` が boolean と整数の混在として拒む形）は、ビューと同じ判定で出さず、理由つきで警告する。
  - 決定: 制約は `ALTER TABLE ... ADD CONSTRAINT 名 CHECK (式)` で、データの後（`<db>.90-constraints.sql`）に出す。既存の行が制約に合わないと復元は失敗する（`NOT VALID` は使わない。黙って通さない）。同じ表の制約名の衝突はエラー。PostgreSQL では制約名が表ごとに一意なので、名前の長さと短縮は外部キーの規則（`internal/writer/postgres.go` の外部キー名の短縮）に揃える。
  - 前提: 書く場所は `internal/writer/postgres.go` の `for _, c := range def.Checks`（今は警告だけ）と、制約ファイルを組む所（`ConstraintWriter` の `WriteConstraints`）。制約ファイルを出す条件（今は外部キーがあるとき）に、CHECK だけの DB も含める。`--rows-per-file` や `--jobs` でファイルが変わらないこと。
  - 前提: 確認は `task test:integration:postgres`（14〜18）。出力を復元し、制約に反する `INSERT` が失敗することと、`pg_constraint` に制約があることを確かめる。MySQL 8.0 / 8.4 と MariaDB の両方で作った DB を入れる。
- 受け入れ条件:
  - [x] 許可リストを通る式の CHECK 制約が `90-constraints.sql` に出る
  - [x] 許可リストを通らない式と、PostgreSQL が拒む形は出さず、理由を警告に書く
  - [x] 制約名が 63 バイトを超えるときは外部キーと同じ規則で短くし、名前の衝突はエラーにする
  - [x] `task test:integration:postgres`（14〜18）で、出力を読み込み、制約に反する行の挿入が失敗することを確かめる
  - [x] README の PostgreSQL の節（出力しないものの一覧を含む）を更新する
- 結果: PostgreSQL 14〜18（MySQL 8.4）と MariaDB 10.11 / 11.4（PostgreSQL 17）で、出力を復元して制約に反する行の挿入が失敗することを確かめた。式の型の食い違いのうち形で見えないものは、復元時に PostgreSQL が拒む（README に記載）。

## B-149 [done|P3] TiDB を読み出し元にできるようにする（`--jobs 1`）
- 概要: B-070 の調査（設計書 11 節）で、TiDB v8.5.7 は `dialect` を足せば `--target mysql` で読めることが分かった。`tidb` の方言を足し、`pingcap/tidb:v8.5.7` で統合テストを通す。`FLUSH TABLES WITH READ LOCK` が使えないので `--jobs 2` 以上は対象外にし、`@@tidb_snapshot` を使う対応は別項目にする。
- 仕様:
  - 決定: 設計書 11 節の B-070 の「方針（案）」(1)〜(7) のとおりに実装する。要点: `internal/source/dialect.go` の `dialectFor` が `VERSION()` に `TiDB` を含む版（`8.0.11-TiDB-v8.5.7`）を `tidb` にする（`mysql8` より先に判定）。セッション設定から `show_create_table_verbosity` を外す。ビュー依存は `viewDefinitions`、既定値の式の判定は 5.7 の方式。ロックは取らず `START TRANSACTION WITH CONSISTENT SNAPSHOT` だけにする。`--jobs` 2 以上は、`FLUSH TABLES WITH READ LOCK` が使えない理由と `@@tidb_snapshot` が未対応であることを書いたエラーで拒否する。出力の書式の差（`/*T![clustered_index] CLUSTERED */`、`utf8mb4_bin`）はそのまま出す。
  - 決定: ビューの `CREATE VIEW` の解析（列名のリストを持つ TiDB の書式）と、`--target sqlite` / `postgres` でビューが出ない件は、この項目の範囲外（README に、TiDB ではビューが出ない旨を書く）。TiDB が黙って捨てる CHECK・降順・`INVISIBLE` の注意も README に書く。
  - 前提: テストの確認は `pingcap/tidb:v8.5.7` だけ（タグを固定）。`task compat:up NAME=tidb` の仕組み（`Taskfile.yml` の `COMPAT_TIDB_IMAGE`、ポート `33081`）を、`task test:integration:one` に渡す形のタスク `test:integration:tidb` に使う。`test:integration` の既定には含めない。`root` は空パスワード。`task test:integration:mysql57` の定義（`IMAGE` / `VERSION` / `PLATFORM` / `TIMEOUT` / `RESTORE_IMAGE`）に倣い、復元先は `mysql:8.4`。
  - 前提: 統合テストのうち TiDB で意味のないもの（`FLUSH TABLES WITH READ LOCK` を前提にするロックのテスト、`--jobs` 2 以上、CHECK・降順・`INVISIBLE`・`MyISAM` を前提にするテスト）は、`isTiDB` のような判定で理由つきで skip する（`isMySQL57` と同じ形）。
  - 前提: README の Compatibility の表の TiDB の行（今は「MySQL 9.x and other MySQL-compatible servers (TiDB and so on)」に含まれて Unverified）を、テストの結果に合わせて分ける。通ったものだけを「Tested」にする。
- 受け入れ条件:
  - [x] `dialectFor` が TiDB を判定し、セッション設定・ビュー依存・既定値の式（`CURRENT_TIMESTAMP`）の読み方を設計書の方針どおりにする
  - [x] `--jobs 2` 以上と、ロックが必要な場合のエラーが、TiDB では理由が分かるメッセージになる
  - [x] 専用の統合テストのタスク（`task test:integration:tidb`。`test:integration` の既定には含めない）で、ダンプと、MySQL 8.4 への復元・データの一致が通る
  - [x] README の Compatibility の表と、CHECK・降順・`INVISIBLE` の注意を更新する
- 結果: TiDB v8.5.7 を読み出し元にできるようにした（--jobs 1 のみ）。task test:integration:tidb で、ダンプと MySQL 8.4 への復元・データの一致を確認。check の対応は B-254。

## B-150 [done|P3] CockroachDB を `--target postgres` の復元先として統合テストに入れる
- 概要: B-071 の調査（設計書 11 節）で、`--target postgres` の出力は CockroachDB v26.4.0 に、コードを変えずに復元でき、行数と値が MySQL 8.4 と一致した。手作業の記録を自動テストにし、README の表を「Tested」にできるようにする。`TestPostgres*` のうち、PostgreSQL 固有の確認（後片付けの `DROP DATABASE ... WITH (FORCE)`、`integer` の型名、`pg_constraint.confdeltype`、`pg_constraint` がクラスタ全体を見ること）は、CockroachDB で読み替えるか skip する。
- 仕様:
  - 決定: writer は変えない（設計書 11 節の B-071 の「方針（案）」）。足すのはテスト、`Taskfile.yml` のタスク、README の表だけ。`integer` が 64 ビットになる差は、復元に影響しないので README の Compatibility の注に 1 行書く。
  - 前提: 起動は `task compat:up NAME=cockroach` と同じ（`COMPAT_COCKROACH_IMAGE`、`cockroachdb/cockroach:v26.4.0`、`start-single-node --insecure`、ポート `33082`）。`MYSQLDANCE_TEST_PG_DSN` に `postgres://root@host:port/defaultdb?sslmode=disable` を渡して `go test -run Postgres ./internal/dump` を流す形のタスク `test:integration:cockroach` を足す。MySQL 8.4 は、出力の元を作るために既存の仕組みで起動する。
  - 前提: CockroachDB かどうかは、接続して `SELECT version()` に `CockroachDB` を含むかで判定する（`isCockroach` のような関数。テストの足元の PostgreSQL の判定と同じ場所に置く）。読み替えるのは、後片付けの `DROP DATABASE ... WITH (FORCE)`（`CASCADE` で足りるならそれに）、`information_schema.columns.data_type` の `integer`（`bigint`）、`pg_constraint.confdeltype`（`NULL`）の 3 つ。`pg_constraint` がクラスタ全体を見る件は、後片付けが効けば起きないが、残った DB を拾うテストは、自分の DB の外部キーだけを比べる形に読み替えるか skip する。
  - 前提: 設計書 11 節の B-071 の記録では、`TestPostgresCrossDatabaseOutputDoesNotDependOnTheOrderOfDatabases`、`TestPostgresDeterministicAndMinimalDiff`、`TestPostgresThenMySQLDumpRemovesTheConstraintsFile`、`TestPostgresRefusesValuesItCannotHold`、`TestPostgresBooleanRuleOnThisServer` は、そのまま通り、ほかの 7 つは上の 3 つの理由だけで失敗した。着手時にもう一度流して確かめる。
  - 前提: README の Compatibility の表の CockroachDB の行（今は「Conditional ... no automated test yet (B-150)」）を、テストの結果に合わせて直す。通った確認だけを「Tested」にする。
- 受け入れ条件:
  - [x] 専用のタスク（`task test:integration:cockroach`。`cockroachdb/cockroach` のタグを固定する。`test:integration` の既定には含めない）で、`TestPostgres*` のうち CockroachDB で意味のあるものが通る
  - [x] CockroachDB で読み替えた確認と、skip した確認を、テストの中に理由つきで残す
  - [x] README の Compatibility の表の CockroachDB の行を、テストの結果に合わせる
- 結果: task test:integration:cockroach を足し、CockroachDB v26.4.0 で TestPostgres* が通る（float のビット比較の 2 件は skip、schemaname の外部キーの読み戻しは省略）。README の表を Tested にした

## B-151 [done|P2] MariaDB 10.11 / 11.4 の統合テストで失敗する 6 件の原因を調べる
- 概要: B-144 の検証で、`task test:integration:mariadb` が 10.11 と 11.4 の両方で `TestTriggersRoundTrip`（`internal/dump`）、`TestLockTimeout`、`TestParallelSnapshotAlignedByGlobalLock`、`TestParallelSnapshotLockWaitsForRunningStatement`、`TestRoutinesKeepSQLMode`、`TestTriggers`（`internal/source`）で失敗した。10.11 では、B-144 の変更を外しても同じ 6 件が失敗した。README の Compatibility の MariaDB の「Tested」と食い違うので、原因を調べ、テストの側かコードの側かを分けて記録する。コードは変えず、直す項目は結果を見てから別に積む。
- 仕様:
  - 調べる対象は `origin/main` のコード（B-144 を含めない）。`task test:integration:mariadb` を 10.11 と 11.4 で実行して失敗を再現し、6 件それぞれのエラーメッセージと原因を確かめる。B-144 の変更が絡むかは、10.11 で B-144 の有無を比べて 1 行書く。
  - 記録先は設計書 `docs/superpowers/specs/2026-11-09-mysqldance-design.md` の 11 節（未確認事項・実機の記録）に、MariaDB の失敗の小節を足す。設計書に「MariaDB の節」という見出しは無い。
  - 原因は「テストの前提の誤り」「実装の誤り」「環境の問題（Docker・イメージなど）」の 3 つに分ける。
  - コードとテストは変えない。直す項目は `mgmt-backlog` で別に積む。
  - 前提: Docker が使え、`task test:integration:mariadb` が実行できる。使えない場合は、`impl-backlog` の規則どおり draft の PR にして項目を完了にしない。
- 受け入れ条件:
  - [x] 6 件それぞれの失敗の原因を、テストの前提（MySQL の挙動の仮定）の誤りか、実装の誤りかに分けて、設計書の 11 節に書く
  - [x] 実装の誤りがあれば、直す項目を `mgmt-backlog` で別に積む（データの欠落や決定性に反するものは P1 か P2）
  - [x] README の Compatibility の MariaDB の行が、結果と食い違うなら直す

## B-152 [done|P2] MariaDB で DB 名つきで作ったトリガーの出力から DB 名を取り除く
- 概要: MariaDB は `SHOW CREATE TRIGGER` に、書かれたとおりの文（`CREATE TRIGGER qexp.trg BEFORE INSERT ON qexp.t ...`）を返し、出力に DB 名が残る。DB 名を変えて復元できない。10.11 と 11.4 で確認した（設計書 11 節、B-151）。MySQL 5.7 も同じ可能性がある。
- 仕様:
  - 直す場所は、トリガーの文から `DEFINER` を取る処理（`internal/schemafile` の `triggers.go` と `StripDefiner` の近く）。`CREATE [DEFINER=...] TRIGGER <名前> <timing> <event> ON <表> FOR EACH ROW` の見出しだけを解析し、トリガー名と `ON` の表名にある DB 名の修飾（`db.name`、`` `db`.`name` ``、`` `db`.name `` など）を取り除く。本体（`FOR EACH ROW` より後）は変えない。
  - トリガーは自分の DB の表にしか付けられないので、修飾の DB 名は常にダンプ中の DB と同じ。取り除いても意味は変わらない。
  - 見出しを解析できないとき（修飾の形が読めない、`IF NOT EXISTS` / `OR REPLACE` が付いているなど）は、黙って通さずエラーにする（「黙って落とさない」）。
  - 5.7 は、`task test:integration:mysql57` で同じ入力を試す。同じ結果なら、同じ変更で直る（`dialect` で分けない）。違えば結果を設計書 11 節に書く。
  - 前提: MySQL 8.0 / 8.4 の出力は変えない（`TestTriggers` の「名前は `` ` `` で囲まれる」期待を保つ）。着手時に、8.x が DB 名つきで作ったトリガーをどう返すかを実機で確かめ、修飾が残るなら同じ処理で取り除く。
  - 前提: 設計書 11 節の B-151 (7) を、結果に合わせて更新する（「別に積む」から「B-152 で直した」へ）。
- 受け入れ条件:
  - [x] DB 名つきで作ったトリガーを MariaDB 10.11 / 11.4 でダンプし、出力に DB 名が残らないことを、先に失敗する統合テストで示す
  - [x] その出力を別の DB 名に復元し、トリガーが復元先の DB にできることを確かめる
  - [x] MySQL 5.7 で同じ入力を試し、結果を設計書に書く（同じなら直す）
  - [x] README の「Triggers」の節を、結果に合わせる

## B-153 [done|P2] MariaDB の統合テストの前提を MariaDB に合わせて直す
- 概要: `task test:integration:mariadb` が 10.11 と 11.4 の両方で 6 件失敗するのは、テストが MySQL の挙動を前提にしているため（設計書 11 節、B-151）。テストの側を直す。実装は変えない。
- 仕様:
  - 原因と直し方は、設計書 11 節の B-151 (1)〜(6) に確定済み。それに従う。
  - MariaDB かどうかの判定は、`isMySQL57` がある 2 か所（`internal/dump/mysql57_test.go` の `env` のメソッドと、`internal/source/itest_test.go` の関数）に、同じ形で `isMariaDB` を足して使う。MySQL での確認は弱めない（MySQL では今の期待を保つ）。
  - `TestTriggersRoundTrip` の名前の正規表現は、引用符つきでも無しでも受ける。`TestTriggers` の「引用符つき」の期待は、MariaDB と 5.7 では「書かれたとおり」を受ける。
  - `TestParallelSnapshotAlignedByGlobalLock` の `STATE` の条件は、`Waiting for global read lock` と `Waiting for backup lock` の両方を受ける。
  - `TestLockTimeout` と `TestParallelSnapshotLockWaitsForRunningStatement` は、MariaDB のときだけ、待たせる文を `UPDATE ... WHERE SLEEP(n) = 0` にする。
  - `TestRoutinesKeepSQLMode` は、MariaDB のときだけ、準備の関数の本体を `RETURN 'x'` にする。
  - 前提: B-152（トリガーの DB 名）とは独立。`TestTriggers` が DB 名の修飾を検査している箇所は、B-152 の担当なので、ここでは変えない（B-152 が先に入れば、その期待に合わせる）。
  - 前提: `task test:integration:mariadb` の実行には Docker が要る。手元の Docker で 10.11 と 11.4 の両方を流して確かめる。
- 受け入れ条件:
  - [x] `TestTriggers` と `TestTriggersRoundTrip` が、MariaDB の「書かれたとおりの名前（引用符なし）」を受ける
  - [x] `TestParallelSnapshotAlignedByGlobalLock` が、MariaDB の `Waiting for backup lock` を受ける
  - [x] `TestLockTimeout` と `TestParallelSnapshotLockWaitsForRunningStatement` が、MariaDB では実行中の `SELECT` を待たないので、待たせる文を `UPDATE` にする（MySQL では今の確認を保つ）
  - [x] `TestRoutinesKeepSQLMode` が、MariaDB で作れる準備（本体のリテラルを単引用符にする）で `SQL_MODE` を確かめる
  - [x] `task test:integration:mariadb` が 10.11 と 11.4 の両方で通り、`task test:integration` も通る

## B-154 [done|P3] トリガー・ルーチン・イベントの本体にある DB 名の修飾を警告する
- 依存: B-152
- 概要: B-152 はトリガーの見出しの DB 名だけを取り除く。本体の `INSERT INTO db.log ...` や `db.fn()` は書かれたまま出るので、別の DB 名に復元すると、元の DB を指し続ける。トリガー・ルーチン・イベントの本体に、ダンプ中の DB 名の修飾があれば警告する。書き換えはしない。
- 仕様:
  - 決定: 警告だけ出す。本体は変えない（任意の SQL なので、書き換えは語句解析が要り誤りやすい）。`WARN` を、オブジェクトごとに 1 件（DB・種類（trigger / procedure / function / event）・名前を示し、本体の文は含めない）。別の DB 名で復元する場合に、元の DB を指し続けることをメッセージに書く。
  - 決定: ビューは対象外。`SHOW CREATE VIEW` が、同じ DB の表にも DB 名の修飾を常に付けるので、全ビューに警告が出てしまう。ビューは別の判断が要る（必要が出てから別項目にする）。README にそのことを書く。
  - 前提: 語句の判定は、文字列・コメント・引用符つきの識別子の中を読み飛ばす字句解析で行う。`` `db`.x ``、`db.x`、`` `db`.`x` `` の形で、`db` がダンプ中の DB 名（`lower_case_table_names` が 0 でないときは大文字小文字を区別しない）のものを数える。誤検出（変数名やラベルが DB 名と同じ、など）は、警告の文言に「may」を使い、本体を変えないので害は警告だけ。字句解析は `internal/schemafile`（`triggers.go` の `StripTriggerDB` の近く）に置き、`internal/writer` のビューの `lexView` とは共有しない（別のパッケージで、対象の文法が違う）。
  - 前提: 警告は `internal/schemafile` の `WriteTriggers` / `WriteRoutines` / `WriteEvents` が返せる形にして、`internal/dump` で `logWarning` に載せる（`--jobs` によらず順序が決まること。DB 名、種類、名前の順）。`--target sqlite` / `postgres` はトリガー等を出さない（出力しないものの警告が既にある）ので、`--target mysql` のときだけ。
  - 前提: 5.7 / MariaDB でも同じ字句解析が通ることを、既存の `task test:integration:mariadb` / `mysql57` で確かめる。
- 受け入れ条件:
  - [x] 本体にダンプ中の DB 名の修飾があるトリガー・プロシージャ・関数・イベントが、DB・種類・名前を示す `WARN` を 1 件出し、本体は出力で変わらない
  - [x] 文字列・コメントの中の `db.x` と、別の DB の修飾は警告しない（単体テスト）
  - [x] 警告の順序が `--jobs` と DB の指定順によらず決まる
  - [x] README の該当節（トリガー等と別の DB 名での復元）を更新し、ビューが対象外であることを書く
- 結果: Warns once per trigger, routine or event whose statement names the dumped database (MentionsDB in internal/schemafile, MySQL writer). Views are not checked.

## B-157 [done|P3] Cloudflare D1 に復元できる出力（`--target d1`）を設計する
- 依存: B-076
- 概要: B-076 の調査（設計書 11 節）で、`--target sqlite` の出力は libSQL にはそのまま通ったが、ローカルの `wrangler` の D1 には、`BEGIN` / `COMMIT` の拒否と、外部キーの常時検査（`PRAGMA foreign_keys=OFF` が効かない）で、そのままでは通らなかった。スキーマとデータを 1 つのファイルにつなぎ、`BEGIN` / `COMMIT` / `PRAGMA foreign_keys` を除き、先頭に `PRAGMA defer_foreign_keys=on` を足せば、全行が一致した。これを出力の形として持つかを決める。決める前に、実サービスの D1 の制限（1 文の長さの上限、`wrangler d1 execute --file` の大きさの上限）を確かめる。
- 仕様:
  - 決定: 出力の形は `--target d1` を `--target sqlite` とは別に足す案にする（`sqlite` のオプションにはしない）。`sqlite` の writer を基に、スキーマとデータを 1 つのファイルにつなぎ、`BEGIN` / `COMMIT` / `PRAGMA foreign_keys` を除き、先頭に `PRAGMA defer_foreign_keys=on` を足す。
  - 決定: `INSERT` は 1 文を 100,000 バイト未満で区切る。区切りは行の内容だけで決める（差分の局所性。件数や位置で決めない）。1 行だけで 1 文の上限を超える行（`BLOB` など）は、黙って落とさずエラーにする（1 行の上限は 2,000,000 バイト）。
  - 前提: 上限は Cloudflare のドキュメント（`https://developers.cloudflare.com/d1/platform/limits/`、2026-12-01 に確認）で、1 文 100,000 バイト、1 文字列・`BLOB`・1 行 2,000,000 バイト、`wrangler d1 execute --file` は 5 GiB、1 問い合わせ 30 秒。実サービス（`--remote`）では試さない。これらを設計書に書く。
  - 前提: コードは変えない。記録は設計書の新しい節（末尾）。11 節の B-076 の記録（`wrangler` のローカルの D1 の結果）を参照する。実装は、案を見てから別項目にする。
- 受け入れ条件:
  - [x] 1 文の長さ・ファイルの大きさ・1 行の大きさの上限を、ドキュメントの出典と確認日つきで設計書に記録する
  - [x] `--target d1` の出力の形（ファイル名、1 ファイルへのつなぎ方、`PRAGMA`、`INSERT` の区切りの規則、上限を超える行のエラー）と、`sqlite` との差を設計書に書く
  - [x] 実装を別項目に分ける案（writer、`--rows-per-file` との関係、README、`wrangler` での確認）を設計書に書く
- 結果: 設計書 24 節に D1 の制限（出典・確認日つき）、`--target d1` の出力の形、実装を分ける案を記録した。コードは変えていない。

## B-158 [done|P3] MySQL 5.5.3 以降に対応する
- 依存: B-080
- 概要: B-080 の調査結果（設計書 11 節）に基づき、`dialectFor` の拒否を 5.5 まで緩め、5.5 は 5.7 向けの `dialect`（`mysql57`）をそのまま使う（B-095 と同じ形）。`dialect` の中身は変えない。確認した版は 5.5.62 だけで、5.5.3 より前は `utf8mb4` がなく実機もないので、対応せず拒否のままにする。5.5.62 は TLS 1.0 までなので、暗号化してつなぐ手段は B-082 の結論による。
- 仕様:
  - 前提: `internal/source/dialect.go` の `dialectFor` は今、`fmt.Sscanf(version, "%d.%d", ...)` で 5.6 / 5.7 を `mysql57` にし、それ以外の 5 系を拒否する。5.5 の判定には 3 つ目の数（パッチ）が要るので、`%d.%d.%d` で読む。パッチが読めない版の文字列は、5.5 としては拒否する。
  - 前提: B-159（TLS の下限を下げるフラグ）はこの項目の時点で未実装。README の 5.5 の注意は、平文（`--ssl-mode disabled`）でしかつながらないことを書く。B-159 が先に入っていれば、そのフラグでつなげる案内に書き換える（設計書 18.6）。
  - 前提: `mysqldance check` の 5.5 での動作（`START TRANSACTION READ ONLY` がない。設計書 11 節の B-080）は、この項目の対象外。README の 5.5 の注意に「`check` は確かめていない」と書く。
  - 前提: 統合テストは、`mysql:5.5`（`--platform linux/amd64`、`--ssl-mode disabled`）の専用タスク `task test:integration:mysql55`（`Taskfile.yml` の `mysql56` / `mysql57` に倣う）。`task test:integration` の既定には入れない。既存の `mysql56` / `mysql57` が落ちるテストがある（設計書 14.8）ので、新しいタスクは 5.5 で通るものだけを対象にし、通らないテストは skip の理由を書く。
- 受け入れ条件:
  - [x] `dialectFor` が 5.5.3 以降の 5.5 を `mysql57` にし、5.5.3 より前と 5.4 以前は拒否のまま。拒否のメッセージを版に合わせる。`dialect` 以外のコードにバージョン固有の分岐を入れない
  - [x] 5.5.62 の実機で統合テストが通る（`mysql:5.5`、`--platform linux/amd64`、`--ssl-mode disabled` の専用タスク。`task test:integration` の既定には含めない）
  - [x] 5.5 の出力（`--target mysql`）を新しい 8.4 と MariaDB に復元して、行数と値が一致する往復テストがある（ゼロ日付、暗黙の `TIMESTAMP` の既定値、日本語を含む）
  - [x] README の対象バージョンと、5.5 の注意（確認した版が 5.5.62 だけであること、TLS を使えず平文になること、`--ssl-mode preferred` と `required` は `unexpected EOF` で失敗すること）、「Compatibility」の表を更新する
- 結果: `dialectFor` が 5.5.3 以降の 5.5 を `mysql57` にした。5.5.62 は `task test:integration:mysql55` で全テストと、8.4・MariaDB 10.11 / 11.4 への往復が通った。公式イメージは証明書がないので `--ssl-mode preferred` は平文に落ち、`unexpected EOF` になるのは証明書を設定したサーバーだけ（README に両方を書いた）。

## B-159 [done|P3] `--tls-min-version` と `--tls-legacy-ciphers` を足して、古いサーバーに TLS でつなげるようにする
- 依存: B-082
- 概要: 設計書 18 節（B-082）の案どおり、TLS の下限（既定 1.2）を下げる `--tls-min-version` と、RSA 鍵交換のスイートを足す `--tls-legacy-ciphers`（既定は偽）を足す。`GODEBUG` に頼らず、5.5.62 と 5.7.21 と 5.7.44 に TLS でつなげる。
- 仕様:
  - 決定: 設計書 18.4 のとおり、2 つの独立したフラグ。`--tls-min-version` は `1.0` / `1.1` / `1.2` / `1.3`（既定 `1.2`）、`--tls-legacy-ciphers` は真偽値（既定は偽。足すスイートは 18.4 の 5 つで、3DES と RC4 は足さない）。版を下げても暗号スイートは自動で足さない。失敗時に版やスイートを下げて再試行しない。
  - 決定: 不正な版の値は使い方のエラー。`--ssl-mode disabled`、と、Unix ソケットでの `preferred`（TLS を使わない）との組み合わせは、起動時にエラー（`ValidateSSL` の流儀）。
  - 前提: 反映先は `internal/source/tls.go` の `tlsConfig` の 4 か所の `MinVersion: tls.VersionTLS12`（`preferred`、`verify-identity`、`verify-ca` / CA 付き `required`、CA なし `required`）。`Config`（`ValidateSSL` の持ち主）に 2 つの欄を足す。
  - 前提: 警告の文面は 18.4 の案を使い、`slog.Warn` を 1 回出す（どちらかが既定から変わったとき）。ハンドシェイクの失敗のヒントは、フラグを指定していないときの TLS の失敗に 1 行足す。対象のエラー（`unexpected EOF` など）は実装で実機の結果から決め、原因を断定せず両方の案を挙げる。
  - 前提: 5.5.62 の実機確認は、B-158 の `task test:integration:mysql55` があればそれを使う。無ければ 5.5.62 は確かめず、5.7.21 と 5.7.44 だけを確かめて、5.5 は B-158 に回す（この項目の受け入れ条件の 5.5.62 は B-158 が先に入った場合のみ）。5.7.21 / 5.7.44 は `task test:integration:mysql57` を基にし、今の `GODEBUG=tlsrsakex=1` をフラグに置き換える。
- 受け入れ条件:
  - [x] 2 つのフラグを `tls.go` の 4 か所に反映し、`--ssl-mode disabled` と、Unix ソケットの `preferred` との組み合わせを起動時に拒否する（単体テスト）
  - [x] 既定のままのときの挙動が今と変わらない（単体テスト）。どちらかが既定から変わったとき、`slog.Warn` を 1 回出す。ハンドシェイクの失敗のヒントを足す
  - [x] 5.7.21、5.7.44 の実機（B-158 が入っていれば 5.5.62 も）で、`GODEBUG` なしで TLS の上のダンプが通る（専用タスクの統合テスト。`verify-ca` も含める）
  - [x] README（フラグの表、TLS の節の警告、5.7 の `GODEBUG` の注意）と「Compatibility」の表を更新する

## B-160 [done|P3] `--compress gzip` で各出力ファイルを `*.sql.gz` にする
- 依存: B-085
- 概要: 設計書 19 節（B-085）の案どおり、`--compress gzip` で各出力ファイルを gzip にして末尾に `.gz` を付ける（出力はディレクトリのまま。`docker-entrypoint-initdb.d` にそのまま置ける）。`IsOwned` を `.sql.gz` にも効かせ、`--compress` を切り替えても古い形式のファイルが残らないようにする。展開した内容は `--compress none` の出力とバイト単位で一致させ、圧縮後のバイト列の保証は同じ Go の版の範囲とする（19.4 の案 A）。
- 仕様:
  - 決定: フラグは `--compress none|gzip`（既定 `none`。出力は今と 1 バイトも変わらない）。gzip のヘッダーは決定的にする（更新時刻 0、名前なし、OS バイトを固定）。圧縮の水準は固定し、実装の最初に決めて README に書く。
  - 決定: `--compress gzip` は `--git-commit`（設計書 17 節の B-084 は実装時に `--git-commit` になった）との同時指定を使い方のエラーにする（圧縮したファイルは git の delta が効かない。設計書 19.5、19.7）。`--archive`（B-161）と同時に指定したら使い方のエラー。ほかの組み合わせ（`--rows-per-file`、`--file-mode`）はそのまま効く。
  - 決定: `--summary`（B-132）が入っていれば、`--compress gzip` との同時指定は使い方のエラーにする（比べるファイルが展開されていない。展開して比べる実装は別項目）。
  - 前提: 書き込みの段階は `internal/dump/dump.go` の `stage`（`create` / `setFinal` / commit）と、`Options.FileWriter`（`wrap`）。gzip の `Close` は書き込みの終わりで呼び、その後に sync と commit を行う。`Close` の失敗は書き込みの失敗として扱う。
  - 前提: 古いファイルの判定は `internal/naming/plan.go` の `Plan.IsOwned` と `internal/naming/naming.go` の `isOwned` / `IsOwnedBy`（名前の末尾 `.sql`、定数 `sqlExt`）。`.sql.gz` も自分のファイルとして扱う。`.gz` の付いていない他人のファイルは触らない。部品の番号（`.0001`）と辞書順の規則は変えない。
  - 前提: 統合テストは `task test:integration`（8.4）と `task test:integration:mariadb`（10.11）。`*.sql.gz` を `docker-entrypoint-initdb.d` に置く形で復元する。5.7 / 5.6 / 8.0 の復元は確かめない（設計書 19.10）。
- 受け入れ条件:
  - [x] 書き込みの後に gzip を閉じてから sync と commit を行い、失敗時に途切れた `.sql.gz` が最終の名前に出ない（単体テスト）
  - [x] 展開した内容が `--compress none` とバイト単位で一致し、同じバイナリで 2 回作った圧縮後の出力も一致する。`--compress` を切り替えた再実行で、前回の別形式のファイルが消える
  - [x] MySQL 8.4 と MariaDB に `*.sql.gz` を復元して、行数と値が一致する（統合テスト）
  - [x] 使い方のエラー（`--git-commit`、`--archive`、B-132 が入っていれば `--summary` との同時指定）が出て、何も読む前に止まる
  - [x] README（フラグ、決定性の保証の範囲、`IsOwned` の変更、`--git-commit` との併用不可）を更新する
- 結果: --compress none|gzip（水準 6）を追加。mysql:8.4 と mariadb:10.11 の docker-entrypoint-initdb.d での復元を確認（設計書 19.11）。--summary の展開しての比較は B-263。

## B-161 [done|P3] `--archive tar` で出力を 1 つの tar にまとめる
- 依存: B-085
- 概要: 設計書 19 節（B-085）の案どおり、`--archive tar` で出力を 1 つの tar にまとめる（`-o` はそのファイルのパス）。表ごとのファイルを一時ファイルに書き、commit のときに名前の順で tar にして、1 回の `rename` で置き換える。一時ファイルの掃除とロックは、アーカイブごとに分ける（共用の置き場で他の実行の一時ファイルを消さない）。
- 仕様:
  - 決定: フラグは `--archive none|tar`（既定 `none`。出力は今と変わらない）。`-o` はアーカイブのファイルのパス。中のファイル名は今のファイル名と同じで、ディレクトリの接頭辞を付けない。`--file-mode` を指定すればその値を `Mode` にし、なければ `0644`。
  - 決定: `--git-commit`、`--compress`（B-160）、`--summary`（B-132）との同時指定は使い方のエラー。`.tar.gz` と zip は積まない。
  - 決定: `-o` が既存のディレクトリのとき、または `--archive` なしで `-o` が通常のファイルのときは、何も読む前に使い方のエラーにする（ディレクトリを消して置き換えない）。
  - 前提: 今の掃除とロックは `internal/dump/dump.go` の `sweepTemps`（`.mysqldance-*.tmp`、`tmpPrefix`）と `internal/dump/lock.go` の `lockFileName`（`.mysqldance.lock`）で、どちらも出力ディレクトリ単位。アーカイブでは、一時ファイルの名前または一時のディレクトリをアーカイブごとにして、掃除の対象をそのアーカイブのものだけにする。ロックは `<アーカイブのパス>.lock`（`*.tar` でない名前）。
  - 前提: tar への書き込みは commit のときに、名前の順（バイト順）で行う。`rename` は 1 回で、一時ファイルはアーカイブと同じファイルシステムに置く。必要なディスクは、設計書 19.8 (2) のとおり。
- 受け入れ条件:
  - [x] 名前の順、`ModTime`、`Uid` / `Gid`、`Uname` / `Gname`、`Mode`、`Format` を固定し、同じバイナリで 2 回作った tar が一致する。展開した内容が通常の出力と一致する（単体テスト）
  - [x] 失敗と `SIGINT` / `SIGTERM` のとき、前回の tar が完全なまま残る。`-o` がディレクトリのとき、または `--archive` なしで通常のファイルのときは、何も読む前にエラーにする
  - [x] 一時ファイルの掃除とロックがアーカイブごとで、同じ置き場の別のアーカイブの実行を妨げない
  - [x] 使い方のエラー（`--git-commit`、`--compress`、B-132 が入っていれば `--summary` との同時指定、`-o` の種類の不一致）が、何も読む前に出る
  - [x] README（フラグ、「Failure handling」、`/docker-entrypoint-initdb.d` に tar を置かない注意）を更新する

## B-162 [done|P3] トリガー・ルーチン・イベントの本体にある `mysql` クライアントのコマンド（`\!` など）を、出力時に拒否する
- 依存: B-086
- 概要: B-086 の確認で、本体の行の途中や継続行の行頭にある `\!` が、復元時に `mysql` クライアントのシェル実行として動くと分かった（先頭のサンドボックス行は、8.0 / 8.4 / 5.7 のクライアントに効かない）。今の検査は `DELIMITER` で始まる行だけ。引用符とコメントの外の `\` コマンドを `writeDelimited` の経路で拒否するか、復元側の設定（`--system-command=OFF`）を README で求めるかを決める。設計書 11 節。
- 仕様:
  - 決定: 出力時に拒否する。トリガー・ルーチン・イベントの本体のうち、引用符とコメントの外に `\` がある本体をエラーにする（本体の名前を示し、本体の中身は含めない）。`\N`（NULL）も `\` なので拒否に含める（安全側。偽陽性は README に書く）。README に `mysql --system-command=OFF` の案内は足さない。
  - 決定: 本体の読み方は、`mysql` クライアントの字句規則に合わせる。`'` `"` `` ` `` の中は `\` を含めて読み飛ばす（`sql_mode` に関わらず `\` でエスケープされると読む。`NO_BACKSLASH_ESCAPES` の本体との食い違いで、クライアントとサーバーの読みがずれる本体は、拒否する側に倒す）。`/* ... */`、`-- `（行末まで）、`#`（行末まで）の中も読み飛ばす。その外にある `\` を見つけたらエラー。
  - 前提: 今の検査は `internal/schemafile/triggers.go` の `hasDelimiterLine`（行頭の `DELIMITER` だけ）で、`triggers.go` / `routines.go` / `events.go` が `writeDelimited` の前に呼ぶ。同じ位置で、新しい検査を 3 種類に効かせる。`DELIMITER` の検査は残す。テーブル・ビュー・データのファイルの出力は 1 バイトも変えない。
  - 前提: 実機の根拠は設計書 11 節の B-086 の記録（8.0.46 / 8.4.13 / 5.7.44 のクライアントで、行の途中と継続行の行頭の `\!` は動き、コメントと文字列の中は動かない）。実装のテストは、その 4 つの形と、`'\''`・`"\""`・`` `\` ``・`/* \! */`・`-- \!`・`# \!` の中の `\` が拒否されないことを押さえる。実クライアントで `\!` が動かないことの再確認（8.4）を統合テストに 1 つ入れる。
  - 前提（実装で追加）: 実機で、`/*! */`・`/*+ */`・`/*M! */`・`$tag$`・`NO_BACKSLASH_ESCAPES`・`ANSI_QUOTES` はクライアントの読みが上の決定と違い、見逃しが出ると分かった。「クライアントの字句規則に合わせ、食い違いは拒否する側に倒す」の決定に沿い、読み方の組み合わせを全部試す。引用やコメントが閉じない本体も拒否する。設計書 11 節の B-162。
  - 前提: 失敗は出力先に触る前ではなく、今の `DELIMITER` の検査と同じ段階（スキーマを書くとき。commit の前の失敗。README の「Failure handling」）で出す。
- 受け入れ条件:
  - [x] 本体の行の途中と継続行の行頭の `\!`（と、ほかの `\` コマンド）が、3 種類のどれでもエラーになり、前回のダンプが残る
  - [x] 引用符とコメントの中の `\` は拒否されない（単体テスト）。`DELIMITER` の検査は今のまま
  - [x] エラーに本体の中身が含まれない
  - [x] README のトリガー・ルーチン・イベントの節に、拒否する条件（`\N` を含む）を書き、設計書 11 節の B-086 の「別の方法」を更新する
- 結果: 引用符とコメントの外の `\` を拒否する検査を、クライアントの add_line に合わせて実装した。cp932 などのクライアントは対象外（B-266）。

## B-165 [done|P2] マスク: ルールファイルと salt を読み込んで検証する（`internal/mask`）
- 概要: 本番データを性能試験・再現試験用に持ち出すため、`DB.TABLE.COLUMN` ごとに変換を宣言する YAML のルールファイルを `--mask-rules` で受け取る。salt は環境変数か `--salt-file` から読み（コマンドラインのフラグでは受け取らない。ファイルの権限が緩ければエラー）、出力にもログにも出さない。salt が未設定・空・短い（16 バイト未満）ならエラーにし、既定の salt は持たない。存在しない表・列、型に合わない変換、重複したルールはダンプの前にエラーにする（`--exclude-table` と同じ検証の流儀）。変換そのものは B-166 以降。書式は関数呼び出しの文字列でなく、`use:` と名前付きの引数を持つ構造化した形にする。変換は入れ子にできる（JSON のパスごとに変換を持つ）。全変換に共通するキー（`domain`、`when`、`on_null`、`on_collision`）を許す。知らない変換名・引数名はエラーにする。ファイルに `version` を持たせる。
- 仕様:
  - 形式は YAML（ユーザーが選択）。`version: 1` が必須で、ほかの値・未知のトップレベルのキーはエラー。依存は `go.yaml.in/yaml/v3` を第一候補にし、実装時に取り込めることと保守状況を確かめて選ぶ（`KnownFields(true)` 相当で未知のキーを拒否できること）。
  - `rules` のキーは `DB.TABLE.COLUMN`。最初のドットの前を DB、最後のドットの後を列、その間を表とする（`--exclude-table` と同じく、ドットを含む DB 名は指定できない）。
  - ルールは `use:`（変換名）と名前付きの引数、共通キー（`domain`、`when`、`on_null`、`on_collision`）を持つ。JSON のパスごとの変換のための入れ子も構造として許す。未知のキー・変換名・引数名はエラー。
  - 変換の登録簿（名前、引数の定義、適用できる列の型）の仕組みをこの項目で作る。実際の変換は B-166 以降で登録する。この項目のテストは、テスト用の変換を登録して通す。
  - 検証はカタログと照合して行い、見つかったエラーはまとめて報告する（`--exclude-table` と同じく、出力ディレクトリに触れる前に判定できる形にする）。エラーにするもの: 存在しない DB・表・列、ビュー、ダンプ対象でない DB、`--exclude-table` で外れた表、生成列（`TableInfo.Columns` に含まれない＝出力されない）、同じ列のルールの重複（大文字小文字だけが違うものも）、変換が列の型に適用できないもの。表名はサーバーの比較規則（`lower_case_table_names`）で、列名は大文字小文字を区別せずに比べる。
  - salt は環境変数 `MYSQLDANCE_SALT` か `--salt-file` の中身から読む（フラグで値は受け取らない。両方あればファイルを優先し、`--password-file` と同じく末尾の改行は取り除く）。空、16 バイト未満はエラー。salt のファイルが group・others から読めるときも、警告でなくエラー（`--password-file` は警告だが、salt は漏れると低エントロピーの値が辞書で戻せるため）。salt の値はエラー文にもログにも出さない。
  - 前提: この項目では CLI のフラグ（`--mask-rules`、`--salt-file`）を配線しない。適用する変換がまだ無く、配線すると、マスクされないままの生データが出力されるため。配線は B-166 で行う。新しいパッケージは `internal/mask`。
  - 前提: 出力の形式は変わらないので、README は B-166 でフラグと一緒に更新する。
- 結果: `internal/mask`（`rules.go`、`registry.go`、`validate.go`、`salt.go`）。YAML は `go.yaml.in/yaml/v3` v3.0.4 を `yaml.Node` で読み、未知のキー・重複キーを拒否して問題をまとめて報告する。レビューを受けて、DB 名も `lower_case_table_names` の規則で比べる、salt のファイルは group・others が書き込めるときもエラーにする、`paths` は空のパスと入れ子を拒否する、整数の引数は `int64` にする、とした。MariaDB の JSON 列（`LONGTEXT`）への `paths` は B-205。
- 受け入れ条件:
  - [x] YAML のルールファイルを読み、未知のキー・変換名・引数名と `version` の違いをエラーにする（単体テスト）
  - [x] `DB.TABLE.COLUMN` のキーを分解し、カタログと照合して、上記のエラーをまとめて報告する（単体テスト）
  - [x] 変換の登録簿があり、テスト用の変換でルールの検証が通る。適用できない列の型はエラーになる
  - [x] salt を環境変数とファイルから読み、空・16 バイト未満・権限が緩いファイルをエラーにする。値はエラー文に出ない

## B-166 [done|P2] マスク: 読んだ行を書き出す前に変換する仕組みと、固定値・NULL 化の変換
- 依存: B-165, B-201
- 概要: `rowSource` を包み、行ごとにルールの変換を適用してから writer に渡す（`--target` を問わず 1 か所で効く。生データはディスクに載らない）。最初の変換は固定値と NULL 化だけ。NOT NULL の列への NULL 化はエラーにする。決定性（同じデータと設定ならバイト一致）を保つ。B-165 では配線しなかった `--mask-rules` と `--salt-file` を CLI に配線し、README を更新する（適用する変換が無い状態で配線すると、マスクされないままの生データが出るため、この項目で初めて配線する）。変換の入力は値だけでなく、同じ行のほかの列と、列の定義（型、長さ、文字集合、NULL 可、UNIQUE か）を含める（`shift_date` の `by` や派生列が行の外を読むため）。変換名とバージョンを HMAC の入力に含め、ツールの更新だけで出力が変わらないようにする（値が変わる改修は新しいバージョンとして足す）。
- 仕様:
  - **変換を入れる場所**（調査で分かった）: `rowSource` の外側を包むだけでは足りない。キーの無い表は、`source.Snapshot.EachRow`（`internal/source/rows.go`）が、**変換の前の生の行**を `extsort` に積んで並べ替える。メモリの上限を超えると、生の行が出力ディレクトリの一時ファイル（`stage.newScratch`）に載る（SIGKILL で残りうる）。さらに、並びが生の値の文字列順になり、マスク後の出力の並びから元の値の順序が漏れる。したがって、変換は `EachRow` の中の、行を読んだ直後（`emit` の前）に掛ける（`EachRow` に変換の引数を足す、など。形は実装時に決める）。キーのある表はサーバーが `ORDER BY` した順のまま、キーの無い表は変換後の行の文字列順で並べる。`dump.rowSource` のインターフェースはそれに合わせて変える。`--target` を問わず、writer に渡る行は変換後だけ。
  - **フラグ**: `--mask-rules FILE`（B-165 の YAML）と `--salt-file FILE`（環境変数 `MYSQLDANCE_SALT` も。B-165 の `internal/mask/salt.go` を使う）。`--salt-file` だけ（`--mask-rules` なし）は使い方のエラー。
  - **salt**（ユーザーが選択）: 使う変換があるときだけ必須。この項目の `fixed` / `nullify` は使わないので、salt なしで動く。`--salt-file` や `MYSQLDANCE_SALT` が渡されたときは、使う変換が無くても検証する（16 バイト未満、権限が緩いファイルはエラー）。変換の登録（`mask.Transform`）に `NeedsSalt` を足す。
  - **変換**（`internal/mask` に登録）:
    - `fixed`: 引数 `value`（必須。YAML の文字列・整数・小数・真偽値）。元の値が NULL のときは NULL のまま。適用する型は、文字列型（`CHAR` / `VARCHAR` / `TEXT` 系）、整数、`DECIMAL`、`FLOAT` / `DOUBLE`、`DATE` / `DATETIME` / `TIMESTAMP` / `TIME` / `YEAR`。`BIT` / `BLOB` / `BINARY` / `JSON` / `ENUM` / `SET` / 空間型は対象外（B-165 の型の検査でエラー）。
    - `nullify`: 引数なし。全ての型に使える。NULL 可でない列はエラー。名前を `null` にしないのは、YAML が `use: null` を文字列でなく null と読むため。
  - **`fixed` の値の検査**（ダンプの前。列の定義は `source.TableDef.Columns` の `Type` / `Nullable` と、`CharacterSet`（B-113 と共有。無ければ足す）で見る）: 文字列は、`CHAR(n)` / `VARCHAR(n)` の n 文字以内で、列の文字集合で表せる（ASCII 以外は `utf8mb4` / `utf8mb3` / `utf8` の列だけ）。整数は型の範囲（`UNSIGNED` を考慮）、`DECIMAL(M,D)` は桁数と小数部に収まる、`FLOAT` / `DOUBLE` は有限の数、日付・時刻はその型の書式（小数秒は列の精度以内）。YAML の型は、文字列型と日付・時刻には文字列、数値型には数値のみ（`"12"` を整数の列に書くとエラー）。
  - **キーの列の制限**: `fixed` は、`TableInfo.OrderBy` の列（主キー、なければ NOT NULL の一意キー）、いずれかの UNIQUE インデックスの列、外部キーの子側の列に使えない（重複・参照切れになる。UNIQUE の検出は B-168、外部キーの追従は B-170）。外部キーの親側（他の表から参照される）の列には、どの変換も使えない。`nullify` は、NULL 可の UNIQUE の列と、NULL 可の外部キーの子側の列には使える（NULL は重複・参照切れにならない）。エラー文に理由（キーの種類）を入れる。
  - **共通キーの扱い**: `domain`、`when`、`on_null`、`on_collision` と `paths`（JSON のパスごとのルール）は、この項目では意味を持たせない。書かれていたら、黙って無視せず、「この版では未対応」というエラーにする（B-165 は読むだけで、値の意味は後の項目）。
  - **変換の入力**: 変換は、値だけでなく、同じ行の全ての列と列の添字、列の定義（型、長さ、文字集合、NULL 可、UNIQUE / 外部キーか）を受け取る形にする（`shift_date` の `by` や派生列が行の外を読むため）。ルールの無い表は変換を掛けない（行ごとのコストを足さない）。ルールのある列の変換は、表ごとに先に解決しておき、行ごとにマップを引かない。
  - **HMAC の鍵の導出**: 変換の登録に `Version`（1 から）を持たせ、`DeriveKey(salt, 変換名, Version)`（HMAC-SHA256）を `internal/mask` に置く。`fixed` / `nullify` は使わない（B-167 が使う）。名前・バージョンが違えば鍵が違うこと、同じ入力は同じ鍵になることをテストする。
  - **カタログ**: ダンプの前に、読んだ DB・表・列から `mask.Catalog` を作って `Rules.Validate` を呼ぶ。`FoldTableCase` は `--exclude-table` と同じ判定（`lower_case_table_names`）に揃える。出力ディレクトリに触れる前（検査 → 古いファイル削除 → 書き出しの「検査」）に失敗させる。
  - **マスクされないもの（README に書く）**: マスクは行のデータだけに掛かる。スキーマの文字列（列の `DEFAULT` と `COMMENT`、`ENUM` / `SET` の値、`CHECK`、パーティションの境界値、ビュー・トリガー・ルーチン・イベントの本体のリテラル、`AUTO_INCREMENT` の現在値）、表名・列名、行数、キーのある表の行の並び（主キーの順）は、変換されない。
  - 前提: `internal/maskbench` は、B-167 で本物の変換が入るまで今のまま置く（B-201 が B-166 で決めるとした点。`fixed` / `nullify` は計測するほどの費用がない）。
  - 前提: ログ・エラー・進捗に、行の値を出さない（列の名前と型は出してよい）。
- 受け入れ条件:
  - [x] `--mask-rules` / `--salt-file` / `MYSQLDANCE_SALT` が配線され、salt は使う変換があるときだけ必須、渡されたときは常に検証される。不正なルール（B-165 の検査と、未対応のキー、キーの列への `fixed`、`fixed` の値の不適合、NOT NULL への `nullify`）は、出力ディレクトリに触れる前にまとめてエラーになる
  - [x] `fixed` と `nullify` が、`--target mysql` / `sqlite` / `postgres` の全てで、writer に渡る行に効く。NULL は `fixed` で NULL のまま
  - [x] キーの無い表で、生の行がソートの一時ファイルに載らず（偽の `SortFile` に書かれたバイトに、生の値が含まれない）、出力の並びは変換後の行の文字列順になる（単体テスト）
  - [x] 同じデータとルールで全ファイルがバイト一致する（2 回の実行、`--jobs 1` と `--jobs 2`）。ログとエラーに値が出ない。MySQL に復元して、変換した列だけが変わっていることを確かめる（統合テスト）
  - [x] README にフラグ、ルールの書式（`fixed` / `nullify`）、マスクされないもの、`--jobs` と並びの扱いを書く

## B-167 [done|P2] マスク: 長さと文字種を保つ決定的な変換（`hash_keep_shape`）
- 依存: B-166
- 概要: `HMAC(salt, 値)` から、元の値と同じバイト長・同じ文字種（ASCII、日本語、絵文字の並び）の値を作る。同じ元の値は常に同じ値になるので、重複の形と行サイズが保たれる。NULL は NULL のまま。列の文字集合・照合順序に収まらない値は作らない。
- 仕様:
  - **登録**: `internal/mask` に変換 `hash_keep_shape` を足し、`DefaultRegistry`（`fixed.go`）に登録する。`Version: 1`、`NeedsSalt: true`、`BreaksKeys: true`、引数なし。適用する型は `fixed` の文字列型と同じ（`CHAR` / `VARCHAR` / `TEXT`。`TINYTEXT`〜`LONGTEXT` を含む）。`BINARY` / `BLOB`（B-189）、`JSON`（B-169）、`ENUM` / `SET`、数値・日付型は対象外（型の検査でエラー）。
  - **文字を 1 文字ずつ、同じクラスの別の文字に写す**（ユーザーが選択）。文字数と UTF-8 のバイト長は、元と必ず同じになる（`CHAR(n)` / `VARCHAR(n)` / `TEXT` の上限に収まる）。クラスは次のとおり。範囲の正確な値は実装時に決め、「全て割り当て済みの文字で、元と同じバイト長」をテストで確かめる。
    - 数字 `0-9` → 数字、`A-Z` → `A-Z`、`a-z` → `a-z`。
    - ひらがな → ひらがな、カタカナ → カタカナ、CJK 統合漢字（`U+4E00`〜`U+9FFF`）→ 漢字。
    - 上のどれでもない 2 バイトの文字 → ラテン拡張 A（`U+0100`〜`U+017F`）、3 バイトの文字 → 漢字、4 バイトの文字（絵文字を含む）→ 絵文字（`U+1F600`〜`U+1F64F`）。
    - **ASCII の数字・英字以外（記号・空白・改行などの制御文字）はそのまま残す**（ユーザーが選択）。`03-1234-5678` → `47-8213-0955` のように区切りと形式が保たれる。漏れるのは、記号の位置と種類。
  - **決定性**: 値は文字列の列の中身（バイト列）だけから決める。同じ値は、表・列・行が違っても同じ値になる。キーは `DeriveKey(salt, "hash_keep_shape", 1)`（`transform.go`）の 1 つで、`BuildContext.Key` で受け取る。キーストリームは `HMAC-SHA256(key, 値)` を、足りない分はカウンタを足して繰り返し、1 文字につき 2 バイトを使う（剰余の偏りを無視できる大きさにする）。時刻・乱数・マップの反復順を使わない。`Func` は複数の goroutine から呼ばれるので、HMAC の状態は `sync.Pool` などで使い回す（共有しない）。
  - **鍵は全列で共通**（ユーザーが選択）: 同じ元の値は、どの列・表でも同じ値になる。B-199 の「列ごとの鍵（`DB.TABLE.COLUMN`）」と B-170 の `domain` の概要は、この前提で見直すこと。値が変わる改修は新しい `Version` として足す（B-166 の規則）。
  - **NULL と空文字列**: NULL は NULL のまま、空文字列は空文字列のまま。
  - **不正な UTF-8 はエラー**: 値が UTF-8 として不正なら、バイト長を保てないので、黙って通さずエラーにする。エラー文に値は入れない（`DB.TABLE.COLUMN` と型だけ。B-166 の「ログ・エラーに行の値を出さない」と同じ）。
  - **文字集合**: 列の `CharacterSet`（`BuildContext.Column`）が `utf8mb4` / `utf8mb3` / `utf8` のときだけ、非 ASCII の文字を出す。それ以外の文字集合（`latin1`、`sjis` など）の列で非 ASCII の値を読んだら、エラーにする（`fixed` の `checkString` と同じ考え方。ダンプの前には値が分からないので、行を読んだときに判定する）。ASCII だけの値は、どの文字集合でも通る。
  - **キーの列の制限**: `BreaksKeys` なので、`fixed` と同じく、`TableInfo.OrderBy` の列、いずれかの UNIQUE インデックスの列、外部キーの子側の列には使えない（ユーザーが選択）。外部キーの親側の列には、どの変換も使えない（既存の規則）。UNIQUE の列を許すのは B-168（衝突の検出）、外部キーの追従は B-170 で、そのときにこの制限を緩める。エラー文はキーの種類を言う（既存の検査をそのまま使う）。
  - **単射でないこと（README に書く）**: 同じ元の値は常に同じ値になるが、違う元の値が同じ値になることもある（1 桁の数字は 10 通りしかない）。短い値は元と同じ値になることもある。照合順序（大文字小文字、アクセントを区別しない等）は見ないので、元で同一視された値が別の値になり、別の値が同一視されることがある（UNIQUE の検出は B-168）。値の種類の数、重複の形、行サイズ、記号の位置、文字クラスの並びは保たれる。salt を知らなければ、元の値は HMAC の鍵が無いと戻せない。
  - **共通キー**: `domain`、`when`、`on_null`、`on_collision` と `paths` は、この項目でも意味を持たせない。書かれていたら B-166 と同じ「この版では未対応」のエラー。
  - **salt**: `NeedsSalt` なので、`hash_keep_shape` のルールがあるのに salt が無ければ、ダンプの前にエラー（B-166 の仕組み）。
  - **性能**: `internal/maskbench`（B-201）の文字列の変換のベンチマークを、本物の変換を呼ぶ形に置き換え、割り当てがほぼゼロであることと、設計書 `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` の目標（文字列だけの変換は、変換なしの 2 倍以内）に収まることを確かめる。実測を設計書の「未確認のこと」の該当項目に反映する。
  - **README**: 「Masking rows」に `hash_keep_shape`（対象の型、文字クラス、そのまま残すもの、鍵が全列で共通なこと、単射でないこと、キーの列に使えないこと、文字集合の制限、salt が要ること）を足し、salt の節の「`fixed`、`nullify`、`keep` は salt を使わない」の記述と `--salt-file` の説明を直す。マスクされない情報（記号の位置など）を書く。
- 結果: `internal/mask/shape.go`（`hash_keep_shape`、`shapeState`）。キーストリームは、ブロック 0 を `HMAC(key, 値)`、以降を `SHA-256(ブロック 0 || 番号)` とし、1 文字に 2 バイト（漢字は 3 バイト）を使う。レビューを受けて、ひらがな・カタカナの入力のクラスをかなのブロック（`U+3041`〜`U+309F`、`U+30A1`〜`U+30FF`）の残りまで広げ、`ー` が漢字にならないようにした。32 B の ASCII で約 450 ns（仮実装の 212 ns より遅い）、割り当ては変換の中で 2 回（出力と `sqlvalue.NewValue` のコピー）。数値は `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` の「B-167 の実測」。文字種を保つ約束はバイト長と文字数、数字・英大小・かな・漢字・絵文字までで、その他の非 ASCII はバイト長だけ（R-230）。B-199（列ごとの鍵）と B-170（`domain`）の概要は、鍵が全列で共通になったことに合わせた見直しが要る。
- 受け入れ条件:
  - [x] `hash_keep_shape` が登録され、文字列型だけに使える。それ以外の型、キーの列（`OrderBy`、UNIQUE、外部キーの子側・親側）、salt なしはダンプの前にエラー（単体テスト）
  - [x] 同じ値は同じ値に、salt や `Version` が違えば違う値になる。文字数とバイト長は元と同じ、数字・英大小・ひらがな・カタカナ・漢字・絵文字・その他の 2・3・4 バイトの文字は同じクラスに写り、ASCII の記号・空白・制御文字はそのまま。NULL と空文字列は変わらない（単体テスト）
  - [x] 不正な UTF-8 と、`utf8*` 以外の文字集合の列の非 ASCII の値はエラーになり、エラー・ログに値が出ない（単体テスト）
  - [x] `--target mysql` / `sqlite` / `postgres` の全てで効き、`--jobs 1` と `--jobs 2` を含む 2 回の実行で全ファイルがバイト一致する。MySQL に復元して、`CHAR(n)` / `VARCHAR(n)` の列に収まり、変換した列だけが変わる（統合テスト）
  - [x] `internal/maskbench` が本物の変換を測り、設計書に実測が反映される。README を更新する

## B-168 [done|P2] マスク: 変換で UNIQUE 制約が壊れる場合を検出してエラーにする
- 依存: B-167
- 概要: UNIQUE の列を変換した結果、別々の値が同じ値になる（長さが足りない、照合順序で同一視される等）場合は、黙って出さずエラーにする。
- 仕様:
  - ユーザーが選択: `hash_keep_shape` の「キーの列に使えない」制限を、UNIQUE インデックスの列（主キー・`TableInfo.OrderBy` の列・外部キーの子側の列でないもの）まで緩める。主キー・`OrderBy`・外部キーは今のまま（B-171、B-170 で扱う）。衝突したら長さを延ばさず、エラーで止める（バイト長を保つ約束のため。`on_collision` は未対応のまま）。
  - ユーザーが選択: 照合順序は、ASCII の英大小文字だけを畳んで比べる。照合順序の名前に `_ci` を含む列（`utf8mb4_0900_ai_ci`、`utf8mb4_general_ci` など）は畳んで、それ以外（`_bin`、`_as_cs`、`binary` など）はバイトの一致で比べる。アクセント・かな・全角半角の同一視は検出しない（復元時に初めて分かりうる。README に書く）。
  - 前提: 列の照合順序をカタログに足す（`internal/mask` の `CatalogColumn`、`internal/source/maskcatalog.go`、`source.TableDef.Columns`。`CharacterSet` と同じ読み方）。
  - 前提: 判定の場所は、変換を掛ける同じ所（`source.Snapshot.EachRow` の `emit` の前、`TableInfo.Mask` の後）。UNIQUE インデックスごとに、そのインデックスの列のうち 1 つ以上がこの項目で許した変換の対象のものだけを見る（変換対象の列を含まないインデックスは、元のデータが一意なので見ない）。どれかの列が NULL の行は比べない（MySQL の UNIQUE は NULL を重複とみなさない）。
  - 前提: 比べるのは、インデックスの列の組（複合は組で）の、畳んだ後のバイト列の SHA-256 の先頭 16 バイト。`internal/extsort`（`Snapshot` の `sortMemory` / `sortFile`）に積み、表を読み終えてから整列して隣同士を比べる。メモリは上限を超えたら一時ファイルに載るが、載るのはハッシュだけで、生の値も変換後の値も載せない。16 バイトのハッシュが偶然一致する確率（約 2^-128 を行数の 2 乗で割った値）は、エラーを出す側に倒れるだけで無視してよい旨を README に書く。
  - 前提: エラー文は `DB.TABLE`、インデックス名、列名、衝突した行数（ペア数でなく、重複する行の数）だけ。値、行の位置、主キーは出さない。表ごとの判定なので `--jobs` を問わず結果は同じ。エラーは通常の失敗として扱い、README の「Failure handling」と整合させる。
  - 前提: ダンプの前の判定（値の空間が行数に足りない列）は、今回はしない。行数は概算でしか分からず、空間は元の値の形で決まるため。README に「衝突は行を読んだときに分かる」と書く。
  - 前提: `fixed` は UNIQUE の列に使えないまま（全行が同じ値になる）。`nullify` は今のまま（NULL 可の UNIQUE に使える）。
  - 前提: `Transform` に、UNIQUE の列を許すかを示す印を足す（名前は実装時に決める）。`hash_keep_shape` だけが立てる。`Catalog.checkKeys`（`internal/mask/validate.go`）がそれを見る。
  - 前提: README の「Masking rows」の `hash_keep_shape` の説明（キーの列に使えない）と、「単射でない」の注意を、UNIQUE の列と衝突の検出に合わせて直す。
- 受け入れ条件:
  - [x] `hash_keep_shape` が UNIQUE インデックスの列に使える。主キー、`OrderBy`、外部キーの列は、今までどおりダンプの前にエラー（単体テスト）
  - [x] 衝突する 2 行（`_ci` の列では大文字小文字だけが違う値の変換後、`_bin` の列ではバイトが同じ値）でエラーになり、衝突しない行は通る。NULL は衝突とみなさない。複合 UNIQUE は組で判定する（単体テスト）
  - [x] 一時ファイルに載るのはハッシュだけで、生の値も変換後の値も載らない（偽の `SortFile` に書かれたバイトを検査する単体テスト）。エラーとログに値が出ない
  - [x] MySQL 8.0 で、短い値の UNIQUE 列に変換を掛けるとダンプが衝突のエラーで止まり、衝突しない列では復元できる（統合テスト）
  - [x] README を更新する

## B-169 [done|P2] マスク: JSON 列の指定したパスだけを変換する
- 依存: B-167
- 概要: JSON 列について `$.profile.email`、`$.phones[*]` のようなパスを指定して、その値だけを変換する。構造（キー、配列の長さ、入れ子）は保つ。パスの項目がない行は何もせず通す。パスはあるが想定した型でない値はエラーにする。数値は読んだ文字列のまま扱い、桁を落とさない。
- 仕様:
  - ユーザーが選択: パスの記法は最小に絞る。`$` で始め、`.キー`（キーは英数字と `_`、先頭は英字か `_`）、`["キー"]`（それ以外の文字を含むキー。JSON の文字列のエスケープ）、`[*]`（配列の全要素）、`[n]`（配列の n 番目、0 から）だけ。フィルター、再帰（`..`）、スライス、`$` だけのパス、負の添字は、書式のエラー。
  - ユーザーが選択: 変換できるのは文字列の葉（`hash_keep_shape`）。`fixed` は葉の型（文字列・数値・真偽値）に合う値だけ。`nullify` は葉に限らずどの値も JSON の `null` にする。JSON の `null` の葉は、どの変換でも `null` のまま。
  - 前提: 規則は `Rule.Paths`（`internal/mask/rules.go`。B-165 が構造を読む）。`validate.go` の `checkUnsupported` が `paths` を拒否している箇所を、このときだけ許す（`domain` などは B-170 など別項目なので拒否のまま）。入れ子の規則の中の `paths` は、今のパーサーどおりエラー。
  - 前提: 検証はダンプの前に、パスの書式、同じ列の 2 つのパスが重なる（一方が他方の中を指す。`$.a` と `$.a.b`、`$.p[*]` と `$.p[0]`）、型が `JSON` でない列、salt の要る変換で salt が無い、を判定してまとめてエラーにする。パスの先の型は、値を読むまで分からないので、行を読んだときに判定する。
  - 前提: パスの項目がない（キーがない、添字が範囲外、`[*]` が空の配列）行は、何もせず通す。パスの途中の型が違う（キーを指すのに根が配列、`[*]` を指すのに配列でない値）、`hash_keep_shape` の葉が文字列でない、`fixed` の値の型が葉と合わない場合は、エラー。エラー文は `DB.TABLE.COLUMN` とパスだけで、値は入れない。
  - 前提: 書き換えは、元の JSON テキストのうち、置換する葉の範囲のバイトだけを差し替える（`encoding/json` の `Decoder`（`UseNumber`）の `InputOffset` などで位置を求める）。キーの並び、空白、他の葉のエスケープ、数値の桁は元のまま保つ。この方針は `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` の「JSON の変換（b）」の、「許すか、バイトを保つ方式にするか」の未決を、バイトを保つ方式に決める。設計書のその項を直す。新しい葉の文字列は、JSON の最小のエスケープ（`"`、`\`、制御文字の `\u00XX`）で書く。
  - 前提: 変換の鍵は、パスに使う変換ごとの `DeriveKey`（B-167 と同じ全列共通。`BuildContext.Key`）。同じ葉の値は、列・パスが違っても同じ値になる。JSON の列の文字集合は `utf8mb4` として扱う。
  - 前提: NULL の列は NULL のまま。MariaDB の JSON 列（`LONGTEXT`）は B-205 まで対象外（今のまま「型が `JSON` でない列」のエラー）。
  - 前提: `internal/maskbench` の JSON の変換のベンチマーク（`encoding/json` で全体を再整形する仮実装）を、本物の実装を呼ぶ形に置き換え、設計書の測定結果と目標（2 KB の JSON の 1 セルあたりの時間とメモリ）に収まることを確かめて反映する。
  - 前提: `B-172` の「当たり行数」には、パスが 1 つ以上見つかった行を数える。B-172 が先に入っていればこの項目が配線し、後なら B-172 が配線する。
  - 前提: README の「Masking rows」に、`paths` の書式、対象の型、バイトを保つこと、マスクされないもの（JSON のキー名、構造）を書く。「Keys that have no meaning yet」から `paths` を外す。
- 受け入れ条件:
  - [x] パスの記法（`.キー`、`["キー"]`、`[*]`、`[n]`）を読み、不正な書式、重なるパス、`JSON` でない列、salt なしがダンプの前にエラーになる（単体テスト）
  - [x] 文字列の葉に `hash_keep_shape`、任意の葉に `fixed` / `nullify` が掛かり、パスのない行は変わらない。型が合わない値はエラーで、エラーに値が出ない（単体テスト）
  - [x] 書き換えない部分のバイト（キーの並び、空白、エスケープ、`12345678901234567890.123456789` のような数値）が元のまま保たれる。置換後も妥当な JSON（単体テスト）
  - [x] `--target mysql` / `sqlite` / `postgres` の全てで効き、2 回の実行と `--jobs 1` / `--jobs 2` でバイト一致する。MySQL 8.0 に復元して、指定したパスだけが変わる（統合テスト）
  - [x] `internal/maskbench` が本物の JSON の変換を測り、設計書に実測が反映される。README を更新する

## B-170 [done|P2] マスク: 外部キーの親子で同じ値にする（`domain`）
- 依存: B-167, B-168
- 概要: ルールに `domain` 名を付けると、同じ domain の列は、表が違っても同じ元の値から同じ値になる。外部キーの子の列と、それを参照される親の列に、同じ変換と同じ `domain` を明示的に書いたときは、`hash_keep_shape` の使用を許し、参照が切れないようにする。外部キーを自動では辿らない。
- 仕様:
  - ユーザーが選択: 外部キーの追従だけを実装する。自動で辿る（書いていない列に変換を足す）ことはしない。ルールに明示した列だけに効く（`--strict-columns` の扱いは変えない）。
  - 前提: B-167 で、鍵は全列共通になった（同じ元の値は、どの列・表でも同じ値）。`domain` を書いたルールは、鍵に domain 名を混ぜて別の鍵にする（`DeriveKey` に domain を足した関数を `internal/mask/transform.go` に置く。domain が空のときは今の `DeriveKey` と同じ値のままで、`Version` は上げない）。`domain` を書かない列は今の共通鍵のまま。
  - 前提: `domain` 名は、英数字と `_` `-`、1〜64 文字。大文字小文字は区別する。違反は書式のエラー。`internal/mask/validate.go` の `checkUnsupported` が `domain` を拒否している箇所を、これだけ許す（`when` / `on_null` / `on_collision` は拒否のまま）。
  - 前提: 外部キーの子の列（`CatalogTable.ForeignKeys` の `Columns`）に `hash_keep_shape` を許す条件は、その外部キーの親の列（同じ位置の `RefColumns`）に、同じ変換・同じ引数・同じ `domain`（どちらも無しも可）のルールがあること。親の列（他の表に参照される。今は `referencedBy` で全ての変換が拒否される）に変換を許す条件は、それを参照する全ての子の列が同じルールを持つこと。複合の外部キーは、列の組ごとに対応づける。違うとき・片方にしかないときは、理由（どの外部キーか）を添えてエラー。
  - 前提: 親の列が主キー・`TableInfo.OrderBy`・外部キーの子の列でもあるときは、今までどおりエラー（並びは B-171、衝突の検出は B-168 が UNIQUE まで）。そのため、この項目で実際に追従できるのは、UNIQUE インデックスの列を参照する外部キーなど。主キーを参照する外部キー（よくある形）は B-171 まで使えない旨を README に書く。
  - 前提: `--exclude-table` で外れた表やダンプしない DB の子は見ない（`referencedBy` の今の扱い）。
  - 前提: B-199 の概要の「列ごとの鍵（`domain`、なければ `DB.TABLE.COLUMN`）」は、B-167 の全列共通の鍵と食い違う。この項目では B-199 を直さず、実装後に B-199 を見直す。B-187（派生列）はこの項目の `domain` を使う前提のまま。
  - 前提: README の「Masking rows」の `domain`（未対応の記述）と `hash_keep_shape` の「キーの列に使えない」を直す。
- 受け入れ条件:
  - [x] `domain` の書式と、鍵への混ぜ方（同じ `domain` なら列・表が違っても同じ値、`domain` が違うか無いと違う値、`domain` が空のときは今と同じ値）が単体テストで確かめられる
  - [x] 外部キーの親子が同じ変換・引数・`domain` を持つときだけ許され、違う・片方だけ・親が主キーのときはダンプの前にエラーになる。複合の外部キーは組ごとに判定される（単体テスト）
  - [x] `--target mysql` / `sqlite` / `postgres` の全てで、子の列の値が親の列の値と一致し、2 回の実行と `--jobs 1` / `--jobs 2` でバイト一致する（単体テスト）
  - [x] MySQL 8.0 に復元して、UNIQUE の列を参照する外部キーが切れずに復元できる（統合テスト）
  - [x] README を更新する

## B-171 [done|P2] マスク: 主キーを変換したときの行の並びを決める
- 依存: B-168
- 概要: 行は主キー順に出力する（決定性の不変条件）。主キーを変換すると、元の順と変換後の順がずれる。変換後の値で並べ直す（`extsort`）か、元の順のまま出すかを決め、キーのない表の「出力文字列順」と `INSERT` の区切りとの関係も確認する。README の「Determinism and ordering」と合わせる。
- 仕様:
  - ユーザーが選択: 主キー（`TableInfo.OrderBy`。主キーが無ければ最初の NOT NULL UNIQUE キー）の列への変換を許し、出力は**変換後のキーで並べ直す**。元の順で出す案と、キーなしの表と同じ出力文字列順にする案は採らない（元の値の順位が漏れる、差分の局所性が落ちる）。
  - 前提: 今は `internal/mask/validate.go` の `Catalog.checkKeys` が、`Transform.BreaksKeys` の変換を `OrderBy` の列に拒否している。`UniqueChecked` の変換（`hash_keep_shape`、`hash_email`）に限り `OrderBy` の列を許す。`fixed` は今のまま拒否。`nullify` の扱いは変えない。
  - 前提: 読み出しの `source.Snapshot.EachRow`（`internal/source/rows.go`）は、キーのある表を `ORDER BY`（文字列系は `CAST(... AS BINARY)`）で流す。`OrderBy` の列に変換が掛かる表だけ、キーなしの表と同じく `extsort`（`sortMemory` / `sortFile`）に変換後の行を積み、読み終えてから変換後のキーの順で出す。積むのは変換後の行だけで、生の行を一時ファイルに載せない（B-166 の既存の約束）。変換が `OrderBy` の列に掛からない表は今のまま（流す）。
  - 前提: 並べ替えのキーは、`orderByClause` と同じ比べ方にする。文字列系（`stringKeyTypes`）はバイト列、整数系は符号つきの数値順。変換した主キーの組に、この 2 種類以外の型（`DECIMAL`、`FLOAT` / `DOUBLE`、`BIT`、日時など）の列が含まれ、サーバーの順を再現できない表は、ダンプの前にエラーにする（黙って違う順で出さない）。
  - 前提: 主キーの衝突は、B-168 の検査（`newUniqueChecker`、`TableInfo.Unique`、`mask.Plan.Uniques`）に主キーの組も載せて検出する。エラー文は B-168 と同じ形（`DB.TABLE`、インデックス名、列名、衝突した行数。値・行の位置は出さない）。
  - 前提: 外部キー: B-170 が拒否している「親の列が主キー・`OrderBy`」を、子の全ての列が同じ変換・引数・`domain` のルールを持つときに許す（`checkKeys` の判定）。子の列が主キーの一部のときも同じ。
  - 前提: README の「Determinism and ordering」の行の順、「Masking rows」の「Columns of keys」「Domains and foreign keys」（主キーを参照する外部キーは使えない旨）、「What is not masked」（主キーの順は変えられない旨）を直す。
- 受け入れ条件:
  - [x] 主キーの列に `hash_keep_shape` / `hash_email` を指定した表が、変換後のキーの順（文字列はバイト順、整数は数値順）で出力される。`--jobs` と `sortMemory` の大小を変えても出力は同じ（単体テスト。実機でサーバーの順と一致することを統合テストで確かめる）
  - [x] 変換で主キーが衝突したら、B-168 と同じ形のエラーで止まり、値を出さない。一時ファイルに生の行が載らない
  - [x] 主キーを参照する外部キーは、子が同じ変換・引数・`domain` のときだけ通り、違うときは理由つきのエラーになる。順を再現できない型の組は、ダンプの前にエラーになる
  - [x] 主キーの列に変換を掛けない表の出力は 1 バイトも変わらない
  - [x] README の上記の節を更新する

## B-172 [done|P2] マスク: ルールごとの当たり行数を報告し、当たらないルールを警告する（`--strict-rules`）
- 依存: B-166
- 概要: パスや列名の書き間違いでマスクが素通りするのを防ぐ。ルールごとに適用した行数をログに出し（値は出さない）、表全体で 0 件のルールは警告する。`--strict-rules` を付けるとエラーにする。
- 仕様:
  - ユーザーが選択: 行数はダンプの終わりにまとめて `INFO` で出す。0 件のルールは `WARN`。`--strict-rules`（`--mask-rules` が必須。単独は使い方のエラー）を付けると、0 件のルールがあれば、ダンプを書き終えたあとに終了コード 1 で終える。出力は消さない（出力は完成したまま。実際に当たったルールは効いているため）。
  - 前提: 「当たった行」は、ルールの列の値が NULL でなく、変換を呼んだ行。ルールごとの数は、`Plan`（`internal/mask/plan.go`）の `plannedRule` ごとのカウンタ（`sync/atomic`。表は並列に読まれる）で数え、ダンプの終わりに `DB.TABLE.COLUMN`・変換名（`use`）・行数・その表で読んだ行数を出す。値は出さない。
  - 前提: 数える対象は、変換を実際に呼ぶルール。`keep`（`NoChange`）と `quasi` だけのルールは数えない（効果がなく、外れようがない）。
  - 前提: 表が空（読んだ行が 0）のときは、0 件でも警告しない。空の表のルールは書き間違いではないため。
  - 前提: JSON のパスのルール（B-169）は、パスが 1 つ以上見つかった行を数える。B-169 が先に入っていればこの項目が配線し、後なら B-169 が配線する（B-169 の前提と同じ）。報告は、パスのルールごと（`DB.TABLE.COLUMN` と `$` のパス）に出す。
  - 前提: ダンプ全体を通すので、表ごとのカウンタを合算する場所は `internal/dump`（`rowSource` を通る表の読み出しが終わったあと）。ダンプが途中で失敗したときは、報告も `--strict-rules` の判定もしない（失敗の理由を隠さない）。
  - 前提: README の「Failure handling」に、`--strict-rules` の終了コード 1（ダンプは完成、出力は残る）を書く。`--help` の文言と README のフラグの表も足す。
- 受け入れ条件:
  - [x] ルールごとの行数が数えられる（NULL は数えない、`keep` は数えない、空の表の 0 件は警告しない）。並列の表を合算しても数が合う（単体テスト）
  - [x] ダンプの終わりに、ルールごとに `INFO` で行数が出て、0 件のルールは `WARN`。ログに値が出ない
  - [x] `--strict-rules` は、0 件のルールがあるとダンプを書き終えたあとに終了コード 1 で終わり、無ければ 0。`--mask-rules` なしは使い方のエラー。ダンプが失敗したときは判定しない（単体テスト）
  - [x] MySQL 8.0 の統合テストで、全部の行が NULL の列のルールが 0 件として報告される
  - [x] README を更新する（フラグ、Failure handling）

## B-176 [done|P2] スキャン: gitleaks / betterleaks 互換の設定ファイルを読み込んで、値に当てる（`internal/scan`）
- 概要: マスク漏れを探す `scan` の検出ルールを、gitleaks 互換の TOML（`[[rules]]` の `regex`、`keywords`、`secretGroup`、エントロピーの閾値、`allowlists`）で受け取る。`path` は `DB.TABLE.COLUMN` に当てる正規表現として読み替える。betterleaks の CEL 式は対象外。サポートする項目の範囲と、`[extend]` の扱いを仕様で決める。
- 仕様:
  - 標準ルール集の同梱は B-204 に分ける（ユーザーが「同梱する」を選択）。この項目は、設定ファイルの読み込みと、値への当てはめまで。CLI への配線は B-177。
  - 検出の意味に関わるキーを解釈する: ルールの `id`（必須）、`regex`、`path`、`keywords`、`entropy`、`secretGroup`、`allowlists`（`regexes`、`stopwords`、`paths`、`regexTarget`、`condition`）と、設定全体の `allowlists`（`[allowlist]` の旧形式も gitleaks 8.x が読むものは読む）。表示だけのキー（`title`、`description`、`tags`）は読んで捨てる。これ以外のキー（betterleaks の CEL 式を含む）は、キーの名前を添えてエラーにする（黙って検出を弱めない）。最終的なキーの一覧は、gitleaks の標準 `gitleaks.toml` が使うキーに合わせて実装時に確定し、設計書か README に書く。
  - 正規表現は Go の `regexp`（RE2）。コンパイルできないもの、`secretGroup` がグループ数を超えるもの、`regex` も `path` もないルール、`id` の重複は、ルールの `id` を添えてエラー。
  - `regex` と `path` が両方あれば両方に一致したときだけ、`path` だけなら `path` に一致したときだけ検出とする。`path` に当てる文字列は `DB.TABLE.COLUMN`。gitleaks の `regexTarget` の `line` は、値全体（セルの文字列）を指すものとして扱う。
  - `keywords` は、大文字小文字を区別しない部分一致の前処理（gitleaks と同じ）。`entropy` は gitleaks と同じ式の Shannon エントロピー。
  - 当てはめの結果は、一致したルール `id` と一致した位置・長さだけを返し、一致した値の文字列は返さない（報告に機密を載せないため）。
  - `[extend]` は、この項目では「B-204 で対応する」旨のエラーにする。
  - 前提: TOML のパーサーを依存に足す（候補は `github.com/pelletier/go-toml/v2`、`github.com/BurntSushi/toml`。未知のキーを検出できることを条件に、実装時に選ぶ）。
- 結果: `internal/scan`（`scan.go`）。TOML は `github.com/BurntSushi/toml` v1.5.0 を、`MetaData.Undecoded()` で未対応のキーを拒否できるので選んだ。対応するキーは設計書の 20.1 の表。標準の `gitleaks.toml` は `internal/scan/testdata/` に置き、全ルールを読み込めることをテストした。レビューを受けて、選んだ `secretGroup` が一致に加わらない・空のときは、検出を落とさず一致の全体を報告する、とした。gitleaks 本体との検出結果の突き合わせはしていない（設計書 20.4）。
- 受け入れ条件:
  - [x] gitleaks 互換の TOML を読み、対応するキーを解釈する。表示だけのキーは捨て、それ以外の未対応のキーはキー名つきでエラーにする（単体テスト）
  - [x] 不正な正規表現、範囲外の `secretGroup`、`regex` も `path` もないルール、重複した `id` が、ルールの `id` つきでエラーになる
  - [x] 値と `DB.TABLE.COLUMN` を渡すと、一致したルールの `id` と位置・長さを返す（`keywords`、`secretGroup`、`entropy`、ルールごとと全体の `allowlists` を含む）。値の文字列は返さない
  - [x] gitleaks の標準 `gitleaks.toml`（テストデータとして取り込む）を、エラーなく読める

## B-177 [done|P2] スキャン: `scan` サブコマンドで列の値を検査し、検出した場所を報告する
- 依存: B-176, B-206
- 概要: 同じスナップショットで行を読み、ルールに当たった `DB.TABLE.COLUMN`・ルール ID・行数を報告する。値そのものは出力しない。表が大きいので、全件読みでも動くようにする（サンプリングは B-182）。
- 仕様:
  - ユーザーが選択: 設定を渡さないときは、組み込みの `pii`（`internal/scan/builtin/pii.toml`。`[extend] useBuiltin = ["pii"]` 相当）だけを使う。`pii-columns`（列名で当てる）は、利用者が設定で `useBuiltin` に書いたときだけ使う。`--scan-config FILE` を渡すと、その設定（`scan.Load`）に従う（設定に `useBuiltin` が無ければ、組み込みは使わない）。
  - ユーザーが選択: 結果は、既定がテキストの表で、`--format json` で 1 行 1 JSON オブジェクト（`scan-k` と同じ形の選び方）。
  - 前提: `mysqldance scan [flags] DB [DB...]`。サブコマンドは、`scan-k`（`cmd/mysqldance/scank.go` の `subcommandScanK`）と同じく、最初の引数が `scan` のときだけ。フラグは `scan-k` の接続系（`-h` `-P` `-u` `--socket` `--password-file` `--ssl-mode` `--ssl-ca` `--connect-timeout` など、`scan-k` に在るもの）、`--exclude-table`、`--no-lock`、`--log-level`、`--log-format` と同じ。固有のフラグは `--scan-config` と `--format table|json`。パスワードは `--password-file` か `MYSQL_PWD`。
  - 前提: 終了コードは、読めて報告できたとき 0（検出があっても 0。検出で失敗にするのは B-179 の `--check`）、動かせなかったとき 2（`scan-k` と同じ番号）。
  - 前提: 検査する列は、`TableInfo.Columns`（生成列を除く、ビューを除く）のうち、型が `BINARY` / `VARBINARY` / `BLOB` 系 / `BIT` / 空間型でないもの。値はサーバーが返す文字列のまま（文字列、数値、日付、`JSON` 全体の文字列、`ENUM` / `SET`）当てる。`JSON` を葉ごとに当てるのは B-178。`BINARY` 系などを検査しないことを README に書く。NULL は検査しない。
  - 前提: 当てるときの `path` は `DB.TABLE.COLUMN`（`scan.Config.Scan`）。1 つの行で同じ（列、ルール）に何回当たっても 1 行と数える。
  - 前提（重要）: 読み出しは、新しい `source.Snapshot` のメソッド（名前は実装時に決める）で、並べ替えず、一時ファイルを使わない。既存の `EachRow` は、キーの無い表で生の行を `extsort` に積み、メモリの上限を超えると一時ファイルに載るため、使わない（scan は生の本番データを読む）。選ぶ列だけを `SELECT` し、`ORDER BY` を付けない。メモリは表の大きさに比例しない。スナップショットと表の選び方（`--exclude-table`、`--no-lock`）は `source.Open` を使うので、同じ時点のダンプと同じになる。
  - 前提: 設定を作る関数（組み込みだけの `*scan.Config` を返す）を `internal/scan` に足す（今は `builtin(name)` が小文字で外に出ていない）。
  - 前提: 報告は `DATABASE`・`TABLE`・`COLUMN`・`RULE`・`ROWS`（当たった行数）・`SCANNED`（その列で調べた行数、NULL を除く）。当たりのある（列、ルール）だけを、DB、表、列、ルール `id` のバイト順で並べる（決定的）。値、値の一部、行の位置は出さない。ルールの `id` と列の名前は出る（README に書く）。
  - 前提: README に「Scanning for sensitive values」の節（フラグ、既定のルール、検出は目安で漏れがないことの保証にならない旨（設計書 20.5 の注意）、値は出ないこと、`BINARY` 系を見ないこと）を足す。
- 受け入れ条件:
  - [x] `scan` サブコマンドが組み込み `pii` か `--scan-config` の設定で、列ごと・ルールごとに当たった行数と調べた行数を、表と JSON で報告する。順序は決定的（単体テスト）
  - [x] 読み出しが `ORDER BY` なし・一時ファイルなしで、`BINARY` 系・`BIT`・空間型・生成列・ビューを読まない（単体テスト。偽の読み取りで、生の行が `extsort` を通らないことを確かめる）
  - [x] 出力・ログ・エラーに、検出した値が出ない（MySQL 8.0 の統合テストで、既知のメール・電話番号を入れて、報告が期待どおりで、標準出力と標準エラーに値が含まれない）
  - [x] `--exclude-table`、`--no-lock`、接続のフラグが `scan-k` と同じに効く。終了コード 0 / 2（単体テスト）
  - [x] README を更新する

## B-178 [done|P2] スキャン: JSON 列は葉ごとに検査し、パスで報告する
- 依存: B-177
- 概要: JSON 列は中の値を葉まで辿って検査し、`$.profile.email` の形で報告する。配列の要素は `[*]` にまとめる。
- 仕様:
  - ユーザーが選択: 検査するのは JSON の**文字列の葉だけ**（数値・真偽値・キー名は検査しない。README に書く）。報告のパスは B-169 のマスクのパスと同じ書式（`$.profile.email`、配列は添字を出さず `[*]`、識別子にできないキーは `["key"]`）。報告するパスの種類に上限を置く。
  - 前提: `scanrun.scanTable`（`internal/scanrun/scanrun.go`）は、`Scannable` な列の値を文字列のまま `cfg.Scan(path, value)` に渡す。型名が `JSON` の列だけ、値を JSON として辿り、文字列の葉（デコード後の UTF-8）を 1 つずつ `cfg.Scan` に渡す。`cfg.Scan` の第 1 引数（許可リストの `paths` が当たる文字列）は今のまま `DB.TABLE.COLUMN` で、葉のパスを足さない（B-206 の決定を変えない）。
  - 前提: MariaDB は JSON を `LONGTEXT` として持つので、JSON 列を見分けられず、今のまま列全体の文字列として当てる（B-205 と同じ事情。README に書く）。
  - 前提: 葉のパスの文字列化は、B-169 の解析（`internal/mask/jsonpath.go`）の逆の関数として、`internal/mask` に足すか共有の小関数にする。キーは JSON の文字列のエスケープで書く。
  - 前提: `Finding` に `Path` を足す（JSON 列の葉のとき `$` で始まる。それ以外の列は空）。報告は `Path` を持つ。同じ（列、パス、ルール）で、同じ行に何度当たっても 1 行と数える（`[*]` の複数の要素も 1 行）。`Scanned` は今のまま、その列で調べた行数（NULL を除く）。並びは DB、表、列、パス、ルール `id` のバイト順。
  - 前提: 上限: 1 つの（列、ルール）で報告する異なるパスは 100 種類まで（定数。フラグにしない）。超えた（列、ルール）は、パスを 1 つも報告せず、`Path` を `*`（`$` で始まるパスと衝突しない）にした 1 行にまとめ、`Rows` はその（列、ルール）に当たった行数にする。超えたかどうかは異なるパスの総数で決まるので、行を読む順に依らず結果は決定的。メモリは種類数の上限で頭打ちになる（ID をキーにした JSON でも膨らまない）。超えたら `WARN`（`database`・`table`・`column`・`rule` つき。パスも値も出さない）をログに出す。
  - 前提: `scan` の表に `PATH` 欄、`--format json` に `path` キーを足す。JSON 以外の列の行は空。値、値の一部、行の位置は出さない（B-177 のまま）。
  - 前提: README の「Scanning for sensitive values」に、葉ごとに見ること・検査しないもの（数値、真偽値、キー名）・`*` の意味・MariaDB は列全体のままを書く。
  - 実装で決めたこと（レビューで確定）: パスだけのルール（`pii-columns` など、列を指すルール）は文書の場所を指さないので、JSON 列では行ごとに全体のテキストへ 1 回だけ当て、`Path` が空の 1 行で報告する（葉ごとには展開しない。文字列の葉が無い文書でも列名のルールは当たる）。JSON として読めない値は全体を 1 つの文字列として検査し、`Path` が空の行にまとめる（100 種類の枠には数えない）。キー名は検査しないが、`PATH` には出る（R-250）。
- 受け入れ条件:
  - [x] `JSON` 列の文字列の葉に当たったルールが、`$.a.b`・`[*]`・`["k"]` の形のパスつきで報告される。数値・真偽値・キー名には当てない（単体テスト）
  - [x] 同じ行で同じ（パス、ルール）に何度当たっても 1 行と数える。出力は行を読む順に依らず決定的
  - [x] 異なるパスが 100 種類を超える（列、ルール）は `*` の 1 行にまとめ、`WARN` を出す。保持するパスの数は上限で頭打ちになる（単体テスト）
  - [x] 表と `--format json` に `path` が出る。値・その一部・行の位置は出ない。JSON 以外の列の報告は、`path` が空な点を除いて変わらない
  - [x] README の「Scanning for sensitive values」を更新する

## B-179 [done|P2] スキャン: マスクのルールで覆われていない検出を「未マスク」として報告する（`--check`）
- 依存: B-165, B-177, B-178
- 概要: 検出した場所を `--mask-rules` のルールと突き合わせ、覆われていないものを未マスクとして出す。`--check` を付けると、未マスクがあれば 0 以外の終了コードで終わる（CI で本番のダンプの前に流す）。
- 仕様:
  - ユーザーが選択: B-178 の後に実装する（JSON 列の検出をパスで突き合わせるため。依存に B-178 を足した）。`keep` のルール、ルールの無い列、`quasi` だけを印したルールは「未マスク」とする（`keep` は「判断した」記録だが、検出が残るので CI で止める）。
  - 前提: `scan` に `--mask-rules FILE` と `--check` を足す。`--check` は `--mask-rules` が無いと使い方のエラー（`--strict-rules` と同じ流儀）。ルールファイルの読み込みと、カタログとの照合（ダンプの前の検証）は `scan-k`（`cmd/mysqldance/scank.go`）と同じ関数を使う。salt は要らない。
  - 前提: 突き合わせの規則。検出（`DB.TABLE.COLUMN`、JSON 列はパスも）が「マスク済み」になるのは、次のとき。(1) JSON 以外の列: その列に、変換のあるルール（`use` が `keep` でないもの。`fixed`、`nullify`、`hash_*` など）がある。(2) JSON 列: その列の `paths` のうち、変換のあるパスが、検出のパスと同じか、その祖先である（`[*]` と `[n]` は B-169 の重なりの規則で比べる）。パスが `*`（B-178 の上限を超えた検出）の場合は、常に未マスク。`DB.TABLE.*` のルールは `keep` だけなので、覆いにならない。
  - 前提: `Finding` に `Masked bool` を足す。`--mask-rules` を渡したときだけ、表に `MASKED`（`yes` / `no`）欄、`--format json` に `masked` キーを足す。渡さないときの出力は変えない。
  - 前提: 終了コード: `--check` で未マスクの検出が 1 件以上あれば 1（結果は先に出力する）。検出が無いか全部マスク済みなら 0。動かせなかったときは 2（B-177 のまま。ルールの誤りやカタログと合わないルールも 2）。
  - 前提: これは「ダンプしたらこのルールで覆われるか」の検査で、出力したファイルに機密が残っていないことの確認ではない（それは B-193）。`scan_replace`（B-188）は今回は覆いとみなさない（未マスク）。README に書く。
- 受け入れ条件:
  - [x] ルールで覆われた検出は `masked = yes`、ルールの無い列・`keep`・`quasi` だけの列は `no` になる。JSON 列は、パスが同じか祖先のルールがあるときだけ `yes` になる（単体テスト）
  - [x] `--check` は、未マスクが 1 件以上で終了コード 1、全部マスク済みか検出なしで 0、ルールファイルの誤りやカタログと合わない場合は 2。結果は終了の前に出力される
  - [x] `--check` だけ（`--mask-rules` なし）は使い方のエラーになる。`--mask-rules` を渡さない `scan` の出力は変わらない
  - [x] 実機の統合テストで、マスクのルールを一部の列にだけ書いたときの結果と終了コードを確かめる（`TestExecuteMarksWhatTheRulesCoverOnAServer`。MySQL 8.0 / 8.4 で通した）
  - [x] README の「Scanning for sensitive values」を更新する

## B-180 [done|P2] スキャン: 個人情報を値から検出する組み込みルール集（メール・電話・郵便番号・カード・マイナンバー・IP）
- 依存: B-176
- 概要: gitleaks 互換の TOML として組み込む。カード番号は Luhn、マイナンバーはチェックデジットで偽陽性を減らす。利用者の設定で足したり外したりできる。検出は目安で、漏れがないことの保証にならない旨を README に書く。
- 仕様:
  - **組み込みの形**（ユーザーが選択）: `internal/scan/builtin/pii.toml` を `go:embed` で取り込む。設定の `[extend]` に `useBuiltin = ["pii"]`（組み込みの名前の配列）と `disabledRules = ["pii-ipv4"]`（rule の `id`。gitleaks にもあるキー）を読めるようにする。利用者の `[[rules]]` が同じ `id` を持てば、利用者のルールが組み込みのルールに優先する。`useBuiltin` の知らない名前と、`disabledRules` の存在しない `id` は、名前を添えてエラー（打ち間違いで無効にしたつもりのルールが残るのを防ぐ）。`[extend]` の `useDefault` と `path` は、今まで通り B-204 までエラー。設定を渡さないときの既定（組み込みを使うか）は B-177（CLI の配線）で決める。B-181 の `pii-columns` も同じ仕組みに乗せる（この項目で `[extend]` の読み込みを作る）。
  - **値の検証（`validate` キー）**: gitleaks 互換の TOML に、ルールのキー `validate` を足す（`luhn` と `my_number`）。正規表現が一致した秘密の値に対して、検証が通ったときだけ検出とする。gitleaks はこのキーを知らないので、検出が増える向き（偽陽性が増えるだけ）にしか影響しない。知らない名前はルールの `id` を添えてエラー。`luhn` は、数字以外（空白・ハイフン）を除いた桁に Luhn。`my_number` は、12 桁の数字（空白区切りを除く）で、最後の桁が検査数字（前の 11 桁を、右から 1〜6 桁目に 2〜7、7〜11 桁目に 2〜6 を掛けた和（確定時の「1〜6」は誤り。5 桁に 6 つの数は対応せず、法令の定めは n−5 = 2〜6。B-180 の実装で直した）を 11 で割った余りが 0 か 1 なら 0、それ以外なら 11 から余りを引いた数）と一致すること。設計書 20.1 の表に `validate` を足す。
  - **ルール**（`id` と、検出の要点。正規表現は実装時に決め、肯定・否定の例でテストする）:
    - `pii-email`: `ローカル部@ドメイン`（ドメインに `.` を含む）。`keywords = ["@"]`。
    - `pii-phone-jp`: 国内形式のハイフン区切り（`0X-XXXX-XXXX`、`0XX-XXXX-XXXX`、`0X0-XXXX-XXXX` など）。ハイフンなしの 10〜11 桁は ID と区別できないので対象外。
    - `pii-phone-intl`: `+` と国番号で始まる E.164（`+` の後に 7〜15 桁。空白・ハイフンの区切りは可）。
    - `pii-postal-jp`: `NNN-NNNN`（先頭の `〒` は可）。ハイフンなしの 7 桁は対象外。
    - `pii-credit-card`: 13〜19 桁（空白・ハイフン区切り可）、`validate = "luhn"`。前後が数字のときは一致させない（長い数字列の一部を拾わない）。
    - `pii-my-number`: 12 桁（4-4-4 の空白区切り可）、`validate = "my_number"`。前後が数字のときは一致させない。
    - `pii-ipv4`: 各 8 ビットが 0〜255 の 4 つ組。許可リストは持たない（外したい利用者は `disabledRules`）。
    - `pii-ipv6`: 8 グループの完全形と、`::` を含む省略形。コロンだけの時刻（`12:34:56`）は一致させない。
  - Go の `regexp`（RE2）で書く（先読みなし）。前後の境界は、非数字・非英数字の捕捉グループと `secretGroup` で表す。
  - 前提: README の「検出は目安で、漏れがないことの保証にならない」という注意は、`scan` のフラグと一緒に B-177 が README に書く（今は `scan` が README に無い）。この項目は、同じ注意を設計書 20 節と `pii.toml` の冒頭のコメントに書く。
  - 前提: 規則に許可リストの `paths` は使わない（B-206 の取りこぼしの影響を受けない）。
- 受け入れ条件:
  - [x] `validate`（`luhn`、`my_number`）が動く。検査数字が合わない 12 桁、Luhn が合わない 16 桁は検出されず、合うものは検出される。知らない名前はエラー（単体テスト）
  - [x] `pii.toml` の全ルールが `Parse` で読め、ルールごとに、検出される例と検出されない例（桁数違い、区切り違い、長い数字列の一部、時刻）の表のテストがある
  - [x] `[extend]` の `useBuiltin` と `disabledRules` が動く（同じ `id` の上書き、知らない名前のエラー、`useDefault` / `path` は引き続きエラー）
  - [x] 検出の結果に一致した値の文字列を載せない（B-176 のまま）。出力は決定的
  - [x] 設計書 20 節に、組み込みの形、`validate`、各ルール、「目安である」旨を書く

## B-181 [done|P2] スキャン: 氏名・住所などを列名から推定する組み込みルール集
- 依存: B-176, B-180
- 概要: 値からは検出できない氏名・住所・自由記述を、`path` だけのルール（regex なし）で列名から推定する（`name`、`氏名`、`address`、`tel` など）。利用者の設定で足したり外したりできる。
- 仕様:
  - **組み込みの形**: B-180 の `[extend] useBuiltin` に乗せる。名前は `pii-columns`（`internal/scan/builtin/pii-columns.toml`）。外すのは `disabledRules`、足すのは利用者の `[[rules]]`（同じ `id` で上書き）。
  - **ルール**は `path` だけ（`regex` なし）。`path` に当てる文字列は `DB.TABLE.COLUMN` なので、列名の部分だけを見る（最後の `.` の後。`(?i)` で大文字小文字を区別しない）。値が NULL・空のセルは `Config.Scan` が検出にしないので、空の列は報告されない。
  - **語の当て方**: 長くて紛れにくい語（`email`、`address`、`birthday`、`postal`、`firstname` など）は、列名の中の部分一致。短い語（`tel`、`zip`、`dob`、`fax`、`name` など）は、`_` / `-` か列名の端で区切られた 1 つの語として一致したときだけ（`tel`、`user_tel`、`tel_no` は一致し、`hotel`、`total` は一致しない）。日本語の語（`氏名`、`住所`、`電話` など）は部分一致。
  - **ルール**（`id` と、当てる語の例。語の一覧は実装時に決め、README でなく設計書 20 節に書く）:
    - `pii-column-person-name`: `first_name`、`last_name`、`full_name`、`family_name`、`given_name`、`surname`、`氏名`、`姓名`、`名前`、`フリガナ`、`ふりがな` など。
    - `pii-column-email`: `email`、`e_mail`、`mail_address`、`メール` など（`mail` だけは `mail_address` のように語として）。
    - `pii-column-phone`: `tel`、`phone`、`mobile`、`fax`、`電話`、`携帯` など。
    - `pii-column-address`: `address`、`addr`、`street`、`住所`、`番地` など。
    - `pii-column-postal`: `zip`、`postal`、`郵便` など。
    - `pii-column-birth`: `birth`、`dob`、`生年月日`、`誕生日` など。
    - `pii-column-gov-id`: `my_number`、`ssn`、`passport`、`マイナンバー`、`旅券`、`card_number`、`card_no` など。
    - `pii-column-freetext`: `comment`、`note`、`notes`、`memo`、`remark`、`備考`、`メモ`、`コメント` など（自由記述。個人情報が混ざりうる）。`description` と `body` は、商品説明などの誤検出が多いので入れない。
    - `pii-column-name-generic`: 列名がちょうど `name` のもの。`products.name` のような誤検出が多いので、上の `pii-column-person-name` とは別のルールにして、外しやすくする。`product_name`、`table_name` は、どのルールにも一致させない。
  - 前提: パスワード・トークンなどの秘密の列名は、この項目の範囲外（個人情報の推定。必要なら別項目）。
  - 前提: 設定ファイルで B-180 の `[extend]` が読めること。B-180 が先に入る。
- 受け入れ条件:
  - [x] `pii-columns.toml` の全ルールが `Parse` で読め、`regex` を持たず `path` だけである
  - [x] ルールごとに、一致する列名と一致しない列名の表のテストがある（例: `users.first_name`、`customers.氏名`、`a.b.user_tel`、`t.birthday` は一致。`t.hotel`、`t.total`、`products.product_name`、`t.description` は一致しない。`products.name` は `pii-column-name-generic` だけ）
  - [x] `useBuiltin = ["pii-columns"]` で有効になり、`disabledRules` で個別に外せ、同じ `id` の利用者のルールが優先する
  - [x] 値が空のセルは検出にならない。出力は決定的
  - [x] 設計書 20 節に、各ルールの語と、「列名からの推定は目安である」旨を書く

## B-184 [done|P2] マスク: ルールに判断のない列があればエラーにする（`--strict-columns`、`keep` ルール）
- 依存: B-165, B-166
- 概要: ルールに書かれていない列をエラーにするモードを、オプションで足す（デフォルトは今のまま、書いた列だけ変換する）。残す列は `keep` と明示する。列が増えたとき、判断なしでは本番のダンプが通らなくなる。B-172 の `--strict-rules`（当たらないルールの検出）とは逆向きの検査。
- 仕様:
  - `keep` は変換の登録（`internal/mask`）に足す。引数なし、全ての型に使える、値を変えない（`NeedsSalt` なし）。B-166 が入れた「ルールの無い列は何もしない」と同じ結果になるだけで、「判断した」という記録になる。
  - `--strict-columns`（既定は無効）: `--mask-rules` が無いときは使い方のエラー。ダンプの前（出力ディレクトリに触れる前）に、出力する全ての表（読む DB の基本表のうち `--exclude-table` で外れないもの）の、出力する全ての列（生成列は出力しないので対象外）に「判断」があるかを調べる。判断は、その列のルール（`keep` を含む、どの変換でも）、または、下のワイルドカードのルール。判断のない列は、`DB.TABLE.COLUMN` の名前を全て並べて 1 つのエラーにする（値は出さない）。
  - **ワイルドカード**（ユーザーが選択）: キーの列の部分に `*` を書いた `DB.TABLE.*` だけを許し、使える変換は `keep` だけ（ほかの変換はエラー）。意味は「その表の、個別のルールが無い列を、全て `keep` とする」。個別の列のルールが優先する。`DB.*.*` と表の部分の `*` は許さない（エラー）。存在しない DB・表、ビュー、`--exclude-table` で外れた表への `DB.TABLE.*` は、通常のルールと同じエラー。同じ表への `DB.TABLE.*` の重複もエラー。`*` という名前の列は、ワイルドカードとして読まれ、個別には書けない（README に書く）。`--strict-columns` なしでも、`DB.TABLE.*` は書ける（結果は同じ）。
  - 前提: `mask.SplitKey` はそのまま使い、`Rules.Validate` が列の部分の `*` を見て、表の全列に展開する。
  - 前提: `quasi` だけを書いた規則（B-196）は、判断に数えない。
  - 前提: README に、フラグ、`keep`、ワイルドカード、列が増えたときの動き（`--strict-columns` ならエラー）、`--strict-rules`（B-172）との違いを書く。
- 受け入れ条件:
  - [x] `keep` が登録され、値を変えない。`--strict-columns` は `--mask-rules` なしで使い方のエラー
  - [x] `--strict-columns` で、判断のない列が `DB.TABLE.COLUMN` の一覧つきのエラーになり、出力ディレクトリに触れない。生成列、ビュー、`--exclude-table` の表は数えない（単体テスト）
  - [x] `DB.TABLE.*: {use: keep}` が、個別のルールの無い列を判断済みにする。ほかの変換、`DB.*.*`、表の部分の `*`、存在しない表への指定、重複はエラー
  - [x] `--strict-columns` なしの動きは変わらない（書いた列だけ変換する）
  - [x] README を更新する

## B-185 [done|P2] マスク: メールアドレスの変換でドメインを予約ドメインに固定する（`hash_email`）
- 依存: B-167
- 概要: テスト環境から本番の利用者にメールが飛ばないよう、変換したメールのドメインを `example.invalid` などの予約ドメインにする。長さを保つため、ローカル部で調整する。
- 仕様:
  - ユーザーが選択: 新しい変換 `hash_email` を足す（`internal/mask` に登録。`hash_keep_shape` とは別の変換で、`DefaultRegistry`（`fixed.go`）に足す）。`Version: 1`、`NeedsSalt: true`。鍵は `DeriveKey(salt, "hash_email", 1)`（全列共通）。
  - 前提: 引数は `host`（文字列、任意、既定 `example.invalid`）。`domain` は全ての規則に共通のキー（`reservedKeys`）なので引数名にできない。`host` は ASCII の英数字・`.`・`-` だけ、1〜253 バイト、`@` を含まない（違反は書式のエラー）。予約ドメイン以外も書ける（README に、本番の利用者に届かない予約ドメイン（`.invalid`、`example.com` など）を勧める）。
  - 前提: 適用する型は `hash_keep_shape` と同じ文字列型（`CHAR` / `VARCHAR` / `TEXT` 系）。`BreaksKeys: true`、UNIQUE の列を許す印も `hash_keep_shape` と同じ（B-168）。外部キーの列には B-170 が入るまで使えない。
  - 前提: 値の最後の `@` で、ローカル部（元のバイト長 L）とドメイン部（元のバイト長 D）に分ける。結果は `ローカル部' + "@" + host` で、ローカル部' は `[a-z0-9]` だけの N = L + D − len(host) バイトの文字列。全体のバイト長は元と同じになる（`host` が ASCII なので、元のローカル部に非 ASCII の文字があっても同じ）。ローカル部' は `HMAC(key, 値の全体)` から作る（キーストリームは `hash_keep_shape` の `shapeState` と同じ形を使い回せる）。同じ元の値は、列・表が違っても同じ値になる。
  - 前提: N が 1 未満（`host` が元のメールより長い。元が短いとき）はエラー。エラー文は `DB.TABLE.COLUMN` と型だけで、値は入れない。`@` を含まない値（メールでない値）もエラー（黙って通さない）。NULL は NULL、空文字列は空文字列のまま。`CHAR(n)` / `VARCHAR(n)` の n を超えない（バイト長が元と同じ）。
  - 前提: 違うメールが同じ値になることがある（ローカル部' が短いとき）。UNIQUE の列では B-168 の検出に任せる。README に、短いメールのローカル部が衝突しうること、ローカル部の記号・大文字が失われること、元のドメインが失われることを書く。
  - 前提: 共通キー（`domain`、`when`、`on_null`、`on_collision`）と `paths` は、ほかの変換と同じく「この版では未対応」。
  - 前提: README の「Masking rows」に `hash_email`（引数、型、バイト長を保つこと、エラーになる場合、衝突）を足す。
- 受け入れ条件:
  - [x] `hash_email` が登録され、文字列型だけに使える。`host` の書式、salt なしはダンプの前にエラー（単体テスト）
  - [x] 結果が `[a-z0-9]+@host` で、バイト長が元と同じ。同じ元の値は同じ値、salt が違えば違う値。ドメイン部が元より長くても短くても長さが保たれる（単体テスト）
  - [x] N が 1 未満、`@` のない値は、値を含まないエラーになる。NULL と空文字列は変わらない（単体テスト）
  - [x] `--target mysql` / `sqlite` / `postgres` の全てで効き、2 回の実行と `--jobs 1` / `--jobs 2` でバイト一致する。MySQL 8.0 に復元して、`VARCHAR(n)` に収まる（統合テスト）
  - [x] README を更新する

## B-187 [done|P2] マスク: 別の列の変換結果から導く列（派生列）の変換
- 依存: B-170
- 概要: `email_lower`、`email_sha256` のように、ほかの列から作られた列を、元の列の変換結果から作り直す（小文字化、ハッシュなどの導出を指定する）。元の列だけを変えると、検索が合わなくなるのを防ぐ。
- 仕様:
  - ユーザーが選択: 同じ表の別の列から、決まった導出を指定して作る。新しい変換 `derive` を足す: `from`（同じ表の列の名前。必須）と `via`（導出の名前の並び。必須。左から順に適用する）。導出は `lower`、`upper`、`trim`、`sha256`、`md5`、`sha1` に限る（ハッシュは 16 進の小文字。入力は UTF-8 のバイト列）。例: `email_sha256` は `via: [lower, sha256]`。チェーン（導出の列を別の導出の `from` にする）と、別の表の列からの導出は、今回は扱わない。
  - 前提: 元の列の変換の結果が要る。今の `Input.Row`（`internal/mask/transform.go`）は「どのルールも掛かる前の行」なので、`Plan.Table`（`internal/mask/plan.go`）が返す変換は、導出でないルールを全部掛けてから、導出のルールを掛ける。導出の列には、変換後の元の列の値を渡す（渡し方は実装時に決める）。
  - 前提: 元の列（`from`）には、ルール（`keep` でもよい）が明示されていなければならない。ルールの無い列から導くのは、マスクし忘れと見分けがつかないのでダンプの前にエラーにする。`from` が導出の列自身、別の `derive` の列、存在しない列、生成列（出力されない列）のときもダンプの前のエラー（`Catalog` の検証で、既存のエラーと一緒に報告する）。
  - 前提: 型は、元の列も導出の列も `CHAR` / `VARCHAR` / `TEXT`。導出した値が列の長さに入らないとき（例: `sha256` の 64 文字が `VARCHAR(32)` に入らない）は、`ColumnType` から分かる範囲はダンプの前に、分からない範囲（`lower` / `upper` が文字数を変える場合）は行を読んだときにエラーにする（値は出さない）。
  - 前提: 元の列が NULL なら導出も NULL。空文字は導出に通す（`sha256` は空文字のハッシュになる）。`lower` / `upper` は Unicode の 1 文字ごとの対応（特殊な規則なし）。サーバーの `LOWER()` と一致しない文字がありうる旨を README に書く。
  - 前提: salt は使わない（`NeedsSalt` なし。元の列の値が既に変換後で、ハッシュに秘密の入力は無いため）。`domain` は書けない（`NoDomain`。元の列に従う）。`when` / `on_null` / `on_collision` は今のまま拒否。
  - 前提: キーの列: `BreaksKeys` と `UniqueChecked` を立てる（`lower` / `trim` は衝突しうるので、B-168 の検査に載せる。主キー・`OrderBy`・外部キーの子の列には、今のまま使えない）。`--strict-rules` の `rows_hit` は元の列が NULL でない行の数で数える。
  - 前提: README の「Masking rows」に `derive` の節を足す。
- 受け入れ条件:
  - [x] `use: derive`（`from`、`via`）が、元の列の変換後の値から導出した値を書く。元の列が変換されても、導出の列が元の列と整合する（`email` を `hash_email`、`email_lower` を `via: [lower]` にしたとき、`email_lower` は変換後の `email` の小文字になる）（単体テスト）
  - [x] 元の列にルールが無い、`from` が自分自身・導出の列・存在しない列・生成列、型や長さが合わない、`domain` を書いた、の各場合が、ダンプの前にエラーになる
  - [x] 導出の列が UNIQUE インデックスにあるとき、衝突は B-168 の検査で検出される。主キー・外部キーの子の列には使えない
  - [x] 決定的で、`--jobs` を問わず同じ出力になる。NULL は NULL のまま
  - [x] README を更新する
- 結果: `internal/mask/derive.go`（`derive`、`from` と `via`）、`ArgStringList`（`via` の引数の型）、`Transform.Derived`、`Plan.Table`（導出のルールは他のルールの後に、書き換え後の行で掛ける）。導出は `lower` / `upper` / `trim` / `sha256` / `md5` / `sha1`。ハッシュの長さは列に入るかをダンプの前に、それ以外は行を読んだときに検査する。元の列の文字集合・導出先の文字集合に入らない文字はエラー。仕様と違う点: B-171 以降は `UniqueChecked` の変換が主キー・`OrderBy` に使えるが、導出は受け入れ条件どおり主キー・`OrderBy`・外部キーの子（と親）の列を拒否した（受け入れ条件がそう書いているため。技術的に無理だからではない。許すかどうかは別項目）。元の列に `DB.TABLE.*` の keep だけではエラー（R-256）。`Coverage` は、元の列が覆われているときだけ導出の列を覆いとする（塩なしのハッシュは覆いにしない）。`rows_hit` は元の列が NULL でない行（R-253）。却下した指摘は台帳の R-253 から R-256。

## B-188 [done|P2] マスク: 自由記述の中の一致した部分だけを、gitleaks 互換ルールで置き換える
- 依存: B-166, B-176
- 概要: コメント欄やログに混ざったメール・電話番号などを、スキャンと同じルールで見つけ、一致した部分だけを B-167 の方式で置き換える。周りの文章と、バイト長は保つ。スキャンの設定をそのままマスクに使える。
- 仕様:
  - ユーザーが選択: 置き換えるのは、スキャンが報告する「秘密の値」の範囲（`secretGroup` があればそのグループ、なければ最初の空でないグループ、なければ一致の全体。設計書 20.2）だけ。周りの文章とバイト長は保つ。対象は `CHAR` / `VARCHAR` / `TEXT` の列だけ。JSON のパスの葉（`BuildLeaf`）への対応は、この項目に含めず、別の項目として積む。
  - 前提: 新しい変換 `scan_replace`（名前は変えてよいが、ルールの書式と README で一貫させる）。引数は `config`（gitleaks 互換の TOML のパス。ルールファイルのあるディレクトリからの相対。`scan.Load`）と `builtin`（組み込みのルール集の名前の並び。`scan.WithBuiltin`、`scan.BuiltinNames`）。どちらか一方を必須とし、両方・どちらも無し・知らない組み込みの名前はダンプの前にエラー。
  - 前提: 当てるのは `Config.Scan(path, value)`（`internal/scan/scan.go`）で、`path` は `DB.TABLE.COLUMN`（`scan` と同じ。許可リストの扱いも同じ）。`Match` の秘密の値のバイトの範囲を集め、重なる・接する範囲は 1 つにまとめる。`regex` を持たない（`path` だけの）ルールの検出は、値の全体を範囲とする。
  - 前提: 範囲ごとの置換は、`hash_keep_shape`（`internal/mask/shape.go`）と同じ方式（文字の種類と長さを保つ。範囲の部分文字列を入力に HMAC）で、鍵は `scan_replace` の名前とバージョンから導く（`DeriveKey`）。同じ元の値は、どの列・表でも同じ値になる。salt が要る（`NeedsSalt`）。`domain` は書けない（`NoDomain`）。不正な UTF-8、`utf8mb4` / `utf8mb3` / `utf8` でない文字集合の列の非 ASCII は、`hash_keep_shape` と同じくエラー。
  - 前提: キーの列: `hash_keep_shape` と同じ（`BreaksKeys`、`UniqueChecked`。UNIQUE インデックスの列は B-168 の検査、主キー・外部キーの子の列は拒否）。
  - 前提: `--strict-rules` の `rows_hit` は、その列で 1 か所以上を置き換えた行の数。自由記述の列で一致が 1 つも無いと「matched no row」の警告になる旨を README に書く（誤りと区別できないため）。
  - 前提: 検出は目安で、漏れがないことの保証ではない（設計書 20.5）。置換されなかった一致（許可リストで外れたもの、規則に当たらないもの）が残る旨を README に書く。B-179 は `scan_replace` を覆いとみなさない。
  - 前提: 正規表現を全セルに当てるので、`internal/maskbench` に計測を足し、結果を `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` に追記する（`pii` の組み込みと、標準ルール集が入った後はそれでも測る）。
- 受け入れ条件:
  - [x] `use: scan_replace`（`config` または `builtin`）が、秘密の値の範囲だけを同じ種類・同じバイト長の文字に置き換え、周りの文章は変えない。同じ元の値は同じ値になる（単体テスト）
  - [x] 重なる・接する一致は 1 つの範囲にまとまり、`path` だけのルールは値の全体を置き換える。許可リストは `scan` と同じに働く
  - [x] `config` と `builtin` の指定の誤り、型の誤り、salt が無い場合は、ダンプの前にエラーになる。UNIQUE の列の衝突は B-168 の検査で検出される
  - [x] 決定的で、`--jobs` を問わず同じ出力になる。NULL は NULL、一致の無い値は変わらない
  - [x] README を更新し、置換のコストを `internal/maskbench` で測って記録する
- 結果: `internal/mask/scanreplace.go`（`scan_replace`、引数 `config` / `builtin`）。`BuildContext` に `Database` / `Table` / `Dir`、`Rules.Dir`（ルールファイルのあるディレクトリ）、`Input.Hit` と `Transform.OwnHits`（`rows_hit` を置換した行で数える）、`Transform.Partial`（B-179 の覆いとみなさない）を足した。`internal/maskbench` に `BenchmarkScanReplace`（一致なしで約 13 MB/s、1 KB で約 77 µs）を足し、結果を `2026-11-18-mask-cost-measurement.md` に追記した。JSON のパスの葉への対応は含めていない。`config` を列ごとに読み直す無駄は B-232。台帳は R-257、R-258。

## B-196 [done|P2] k の測定: 準識別子の列の組で、k の最小値と k 未満の行数を報告する
- 依存: B-165
- 概要: `quasi: true` の印を付けた列の組について、同じ値の組を持つ行数（k）の分布を、スナップショットの集計で数えて報告する。値は出さず、件数だけを出す。`--k N` を付けると、N 未満の行があれば 0 以外の終了コードで終わる。
- 仕様:
  - **印の置き場所**（ユーザーが選択）: マスクのルールファイル（B-165）の共通キー `quasi`（真偽値）。`use` と一緒に書いてもよく、`quasi: true` だけを書いた規則（`use` も `paths` も無い）も許す。後者は、ダンプでは何もしない（B-166 が入っていれば、変換の解決で `Use` が空の規則を飛ばす。B-184 の `--strict-columns` は、これを判断に数えない）。`paths` と一緒の `quasi` はエラー。`quasi: false` は、書いていないのと同じ。`reservedKeys`（`internal/mask/rules.go`）に足し、`Rule.Quasi` として読む。検証（存在しない列、生成列、重複、ビュー）は B-165 の `Rules.Validate` をそのまま使う。変換の型の検査は、`use` がある規則だけ。
  - **コマンド**: サブコマンド `mysqldance scan-k`（B-202 の記述の名前）。`os.Args[1]` が、サブコマンドの名前と完全に一致するときだけサブコマンドとして扱い、そうでなければ今のダンプ（`mysqldance [flags] -o DIR DB...`）。DB の名前がサブコマンドと同じなら、フラグを先に書く（`mysqldance -o out scan-k`）。README に書く。B-122 の `check` と B-177 の `scan` も同じ仕組みに乗る（最初に入れた項目が、この振り分けを作る）。
  - **フラグ**: ダンプと同じ接続フラグ（`-h` `-P` `-u` `--socket` `--password-file` `--ssl-*`）、`--log-level`、`--log-format`、`--exclude-table`、`--no-lock`、`--mask-rules FILE`（印を読む。salt は要らない）、`--k N`（1 以上の整数。無ければ報告だけ）、`--format table|json`（既定 `table`）、対象 DB。出力ディレクトリ（`-o`）は取らない。ファイルを作らない。
  - **測り方**: 印のある列を 1 つ以上持つ表ごとに、その表の印のある列全てを 1 つの組（準識別子）とする。`SELECT cnt, COUNT(*) FROM (SELECT COUNT(*) AS cnt FROM 表 GROUP BY 列...) g GROUP BY cnt ORDER BY cnt` を、ダンプと同じスナップショットで流す（値はサーバーから出ない）。NULL は 1 つの値（NULL どうしが同じ組）。文字列の列（`CHAR` / `VARCHAR` / `TEXT` 系 / `ENUM` / `SET`）は、`CAST(列 AS BINARY)` でバイト単位に比べる（照合順序で `A` と `a` が同じ組になると、k を大きく見積もる。保守側に倒す）。表をまたぐ組、JOIN は対象外（README に書く）。`GROUP BY` の費用（全行を読み、一時表を使う）を README に書く。
  - **報告**: 表ごとに、行数、組の数、最小の k、k の分布（k = 1、2、3、4、5、6〜9、10〜99、100 以上の、それぞれの行数）、`--k N` のときは k < N の行数。空の表は、行数 0、最小の k は無し（違反にしない）。列名は出してよいが、値は出さない。表は DB・表の名前順（決定性）。`table` は標準出力に表、`json` は 1 行 1 表の JSON Lines。ログは標準エラー出力（`check` の 13.5 と同じ流儀）。
  - **終了コード**（`check` の設計書 13.5 に揃える。ダンプの 0 / 1 とは別）: 0 = 実行でき、`--k` が無いか、k < N の行が無い。1 = `--k N` で、k < N の行がある。2 = 実行できなかった（フラグの誤り、接続の失敗、ルールファイルの誤り、問い合わせの失敗）。
  - 前提: `--jobs` は取らない（表を順に測る）。測るのは、マスクの前の、サーバーの値。マスク後のダンプファイルを測るのは B-197。
- 受け入れ条件:
  - [x] `quasi` が `use` と一緒でも単独でも読め、`paths` との組み合わせと、存在しない・生成列・ビューへの印は、B-165 と同じ形のエラーになる。ダンプは `quasi` だけの規則で何も変えない
  - [x] 偽のクエリ結果で、分布・最小の k・k < N の行数が正しく出る。空の表、NULL を含む組、`--k` の有無（単体テスト）
  - [x] 実機（MySQL 8.0 / 8.4 と、5.7・MariaDB は `task test:integration:mysql57` / `mariadb`）で、NULL が 1 つの組になり、`A` と `a` が別の組になる。出力に値が含まれない（統合テスト）
  - [x] 終了コード 0 / 1 / 2 と、`table` / `json` の出力が決定的。既存のダンプのコマンドラインは変わらない（`mysqldance -o out scan-k` は DB `scan-k` のダンプ）
  - [x] README（サブコマンド、フラグ、`quasi`、測り方と限界、終了コード）を更新する

## B-201 [done|P2] 調査: 行ごとの変換（HMAC、JSON の解釈）がダンプ時間とメモリに与える影響を測る
- 概要: マスクは行ごとに HMAC と、JSON 列ではパースと再出力を行う。数億行の表でダンプ時間がどれだけ延びるかは実測しないと分からない。製品のコードは変えず、計測の結果と再現手順を設計書に書き、変換ありのダンプ時間の目標（変換なしの何倍以内か）を提案する。実装の項目（B-166 以降）はこの結果を見てから始める。
- 仕様:
  - 製品のコード（`_test.go` 以外）は変えない。計測のコードは、テストだけを置く新しいパッケージ `internal/maskbench` の Go ベンチマークにする（`go test -bench` のときだけ動き、`task test` には影響しない）。
  - 変換の計測は DB なしの合成データで行う: (a) HMAC-SHA256 から、元と同じバイト長・文字種の値を作る処理を、セルのバイト長（8、32、256）と文字種（ASCII、日本語、絵文字）を変えて測る（ns/セル、`-benchmem` の B/op と allocs/op）。(b) JSON 列のパース・指定パスの書き換え・再出力を、セルの大きさ（約 200 B、2 KB、20 KB）を変えて測る。数値を読んだ文字列のまま保つ方式で測る。(c) `b.RunParallel` と `GOMAXPROCS` を 1・2・4・8 にして、並列の伸びを測る（`--jobs` の読み出しがそれぞれ別の goroutine で変換するため）。
  - ダンプ全体の基準は、`task sample:big ROWS=1000000` の変換なしのダンプの所要時間と、行・バイトあたりの速度（README の「Big tables for measuring performance」の手順）。変換ありの見積もりは「列数 × ns/セル × 行数」を基準の所要時間と比べて出し、数億行へは行数に比例して外挿する。外挿であることを結果に明記する。
  - メモリは、変換が行を保持しない（1 セルずつ処理する）ことと、JSON の最大のセルで B/op がどれだけ要るかで見る。
  - 結果は `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` に書く。内容は、計測した機材（CPU、メモリ、Docker）、コマンド、表、目標の提案（変換なしの何倍以内か）、満たせないときの対策の案（行の変換を goroutine で並列にして順序を保つ、同じ値の結果のキャッシュ、JSON の部分的なパースなど）。
  - 前提: ベンチマークのコードはリポジトリに残す（再現手順のため）。B-166 以降で変換の実装ができたら、そちらの `_test.go` に移すかを B-166 で決める。
- 結果: `internal/maskbench`（`maskbench_test.go`）と `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md`。文字列の変換は 32 B で約 210 ns（割り当てなし）、JSON は 2 KB で約 53〜57 µs。JSON の並列は GC の競合で `GOMAXPROCS` を増やしても伸びず、`GOGC=400` で 8 並列が約 3.2 倍速になった。変換なしのダンプは 100 万行 × 6 表で 83 秒。目標は「行サイズが同程度の表で、変換なしの 3 倍以内」と提案した（見積もりは外挿）。実装時に決めること（JSON のキー順・エスケープの正規化、巨大なセルの上限）を文書の「計測するものの定義」と「読み方」に書いた。
- 受け入れ条件:
  - [x] セルの長さ・文字種・JSON の大きさを変えて、変換の ns/セルと B/op、allocs/op を測る（`internal/maskbench`、製品のコードは変えない）
  - [x] `GOMAXPROCS` を 1・2・4・8 にして、並列の伸びを測る
  - [x] `task sample:big ROWS=1000000` の変換なしのダンプを基準に、変換ありの所要時間を見積もる（外挿であることを明記）
  - [x] 結果と再現手順を `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` に書き、目標と、目標を満たせないときの対策の案を示す

## B-202 [done|P2] 表の読み出し中に、一定時間ごとの進捗を `INFO` ログで出す
- 概要: 今の進捗は、表を書き終えたときの 1 行（`table dumped`）だけで、数億行の表では途中が見えない。一定時間ごとに、行数・バイト数・速度（rows/s、bytes/s）と、`information_schema.TABLES.TABLE_ROWS`（概算）からの残り件数・残り時間を `INFO` ログに出す。値は含めない。概算を超えたら 99% で止め、概算である旨を示す。出力ファイルには影響させない（決定性）。`--jobs` が 2 以上のときの出し方を仕様で決める。README の「Progress」節を更新する。B-201 の計測、`scan`、`scan-k` でも使える土台。
- 仕様:
  - フラグは `--progress-interval DURATION`（既定 `10s`、`0` で無効、負の値と読めない値は使用法エラー）。
  - 一定時間ごとに、全体で 1 行の `dump progress`（`INFO`）を出す（ユーザーが選択。`--jobs` が 2 以上でも 1 本）。属性: `rows`（これまでに読んだ行の合計）、`bytes`（書いたバイトの合計）、`tables_done`、`tables`（出力する表の数）、`approx_rows`（出力する表の `TableInfo.ApproxRows` の合計）、`percent`、`rows_per_sec`（直近の区間の速度）、`eta`（開始からの平均速度で残りを割った概算）、`running`（読んでいる表を `db.table` の名前順で並べたもの）。
  - `approx_rows` が 0 のときは `percent` と `eta` を出さない。`rows` が `approx_rows` を超えたら、`percent` は 99 で頭打ちにし、`eta` を出さない（概算であることは README に書く）。`--exclude-table` で外した表とビューは数えない。
  - 値（行の内容）、パスワード、接続文字列は含めない。出力ファイルには影響させず、全ファイルのバイト一致（決定性）を保つ。最初の記録は、`--progress-interval` が経ったとき。それより早く終わる実行には出ない。`dump finished` の後には出さない。
  - 実装の前提: `writeTable` の行数のカウンタと `countingFile` のバイト数を atomic で共有する集計を `internal/dump` に置き、ticker の goroutine がそれを読んで記録する（行ごとの処理にロックを足さない）。時計は差し替えられるようにして、テストで時間を進める。ダンプが失敗・中断したら goroutine は止める。B-203 のバーもこの集計を読む。
  - README の「Progress」の表と、`main.go` の usage を更新する。
- 結果: `internal/dump/progress.go`。`--progress-interval`（既定 10s、`0` で無効、負の値と読めない値は使用法エラー）。`rows` と `bytes` は atomic の集計、読んでいる表・完了数・概算は表の開始・終了ごとにロックして更新し、ticker の goroutine が一定時間ごとに全体で 1 行の `dump progress` を出す。`percent` は概算に達したら 99 で止め、`eta` は概算が 0・行が 0・概算以上・Duration の溢れるときは出さない。複数 DB のときの `tables` と `approx_rows` は、読んだ DB までの合計（README に記載）。
- 受け入れ条件:
  - [x] `--progress-interval`（既定 10s、0 で無効、不正な値は使用法エラー）が動く
  - [x] 偽の時計と偽の `rowSource` で、`dump progress` が一定時間ごとに上記の属性で出る（単体テスト）
  - [x] `--jobs` が 2 以上でも 1 本で、`running` に読んでいる表が名前順で出る
  - [x] `approx_rows` が 0 のとき `percent`・`eta` が出ず、超えたとき `percent` が 99 で止まり `eta` が出ない
  - [x] 出力ファイルが、記録を出さない場合とバイト一致する。README の「Progress」と usage を更新する

## B-203 [done|P2] 端末のときにプログレスバーを描く（`--progress auto|bar|log|none`）
- 依存: B-202
- 概要: 標準エラーが端末のときだけ、B-202 の進捗から、`\r` で 1 行のバーを描く（ライブラリは使わない）。`--jobs` が 2 以上のときは、全体で 1 本にして、読んでいる表を示す。バーを出すときは、ログも同じ出力口を通し、バーを消してから出す。`auto` は端末ならバー、そうでなければログ。
- 仕様:
  - **フラグ**: `--progress auto|bar|log|none`（既定 `auto`。ほかの値は使い方のエラー）。`auto` は、標準エラーが端末ならバー、そうでなければ `log`。`bar` は、端末でなくてもバー（`\r` を含む行をそのまま書く。README に書く）。`log` は B-202 の `dump progress` の記録（今の動き）。`none` はバーも記録も出さない。
  - `--progress-interval`（B-202）は `log` の間隔だけを決める。バーの更新には効かない。`bar` のときは `dump progress` の記録を出さない（バーが同じ情報を示す）。`--progress-interval 0` は `log` の記録を出さない（今のまま）。端末で `auto` にすると、バーが出て記録は出なくなる（今までと変わる点。README に書く）。
  - **バーの内容**: `internal/dump/progress.go` の `report` が組み立てる値（rows、bytes、tables_done / tables、`percent`（概算に達したら 99 で止める）、`rows_per_sec`、`eta`（出す条件は `report` と同じ））を、記録とバーの両方が使えるよう関数に切り出す。1 行 = 進み具合のバー（`percent` があるときだけ。無いときはバーなしで件数だけ）、行数、バイト数、速度、`eta`、読んでいる表（`--jobs` が 2 以上でも全体で 1 本。名前順で先頭の何件かと `+N`）。`approx_rows` が 0 のときは `percent` と `eta` を出さない。
  - **更新**: バーは 250ms ごとに描く（`--progress-interval` と独立の固定値。時計は B-202 の `clock` を使い、テストで差し替える）。1 行の幅は、端末の桁数（取れなければ `COLUMNS`、それも無ければ 80）から 1 を引いた文字数までに切り詰める（折り返すと `\r` で消せなくなる）。バーを消すときは `\r` と空白で上書きし、ANSI のエスケープは使わない（Windows の古いコンソールでも動かすため）。
  - **ログとの両立**: バーを出す間は、ログ（`slog` のハンドラー）の出力先を、バーの出力口と同じ `io.Writer` に包む。ログ 1 件の書き込みの前にバーの行を消し、書いた後にバーを描き直す（ロックで直列にする）。ダンプの終了時（`dump finished`、エラーの記録の前）にバーを止めて消す。バーの goroutine は、`progress.stop` と同じく、失敗・中断でも止める。
  - **端末の判定**: 標準エラーが端末か、桁数はいくつか。新しい依存は足さず、`go.mod` にある `github.com/mattn/go-isatty` と `golang.org/x/sys` で足りるかを確かめる（足りないときだけ `golang.org/x/term` を検討する）。
  - 出力ファイルには影響させない（決定性）。バーとログに値を出さない。
- 結果: `internal/dump/progressbar.go`（`ProgressBar`: `\r` と空白だけで 1 行を描き、ログの書き込みの前に消して後で描き直す。全角は 2 桁、制御文字は `?` にして、桁数で切り詰める）、`internal/dump/progress.go`（`stats` を記録とバーで共有、`startProgressBar` は 250ms ごと）、`cmd/mysqldance/terminal.go` と `termsize_*.go`（`go-isatty` と `x/sys` で端末と桁数を判定。新しい依存なし）。`--progress auto|bar|log|none`（不正な値は使用法エラー）。バーのときはログをバーの出力口に通し、`--progress-interval` は `log` だけに効く。バーの速度は開始からの平均。レビューの指摘で、表名の全角・制御文字への対策を足した。
- 受け入れ条件:
  - [x] `--progress`（既定 `auto`、不正な値は使い方のエラー）が動き、`auto` は端末ならバー、端末でなければ今までと同じ `dump progress` の記録になる
  - [x] 偽の時計と偽の端末で、バーが `\r` つきの 1 行で描かれ、`percent` / `eta` の出る条件、`--jobs` が 2 以上のときの 1 本と読んでいる表、幅での切り詰めが期待どおり（単体テスト）
  - [x] バーの途中でログを出すと、バーが消されてからログが書かれ、描き直される。ダンプの終了・失敗・中断でバーが残らない
  - [x] `none` はバーも記録も出さず、`bar` では `dump progress` の記録が出ない。出力ファイルは変わらない（バイト一致）
  - [x] README の「Progress」節と `main.go` の usage を更新する

## B-204 [done|P2] スキャン: gitleaks の標準ルール集を同梱し、`[extend] useDefault = true` に対応する
- 依存: B-176, B-206
- 概要: ユーザーが「同梱する」を選んだ。gitleaks の標準 `gitleaks.toml` を、バージョンを固定して `go:embed` で取り込み、`[extend] useDefault = true` で標準ルールの上に利用者のルールを足せるようにする（同じ `id` は利用者のルールが優先）。MIT のライセンス表示を併記する。標準ルールが使うキーを B-176 が読めない場合は、黙って落とさず、B-176 の範囲を広げるか、そのルールを外して一覧を README に書く。更新の手順（`task` から取り込む。B-176 のテスト用には `task fetch:gitleaks-config` が `internal/scan/testdata/` へ取得するだけで、リポジトリには置いていない。同梱するときは `go:embed` のためにコミットが要るか、ビルド時に取得するかも決める）と、設定を渡さないときの既定（標準ルールだけを使うか）を、仕様で決める。`[extend] path` は対象外。
- 仕様:
  - ユーザーが選択: 標準ルール集（gitleaks の `config/gitleaks.toml`）は**ビルド時に取得**して `go:embed` で取り込む（リポジトリには置かない）。さらにユーザーが選択: 取り込みは**ビルドタグ**（名前は `gitleaks_default`）で切る。タグなしの `go build ./cmd/mysqldance` と `go install` は今のまま通り、そのビルドで `[extend] useDefault = true` を書いたときは「このビルドには標準ルールが入っていない」というエラー（キー名とタグ名を含む）にする。`task build`、`task snapshot`（GoReleaser）、コンテナ、リリースはタグを付けて、取得したファイルを取り込む。
  - 前提: 取得は今の `task fetch:gitleaks-config`（`Taskfile.yml`。`GITLEAKS_VERSION` で版を固定。今は `internal/scan/testdata/gitleaks.toml` に取得してテストが読む）を使い回し、取得先をテストと埋め込みで 1 つにする（場所は実装時に決め、`.gitignore` に足す）。版に加えて SHA-256 を `Taskfile.yml` に固定し、取得したファイルが一致しないときはエラーにする。更新の手順（版と SHA-256 を直して取得し直す）を `Taskfile.yml` のコメントと README に書く。
  - 前提: `[extend] useDefault = true` を `internal/scan/scan.go` が読む（今は `useDefault` と `path` を B-204 の名前つきのエラーで拒否している。`useDefault` の拒否はやめ、`path` の拒否は残す）。標準ルールの上に利用者のルールを足し、同じ `id` は利用者のルールが優先する。`useBuiltin`（B-180）と併記できる。優先は 利用者 > 組み込み（`pii` など）> 標準。`useDefault = false` は何も足さない。
  - 前提: 標準ルール集を取り込むときの許可リストは、B-206 で決めた方針（設計書 20.2 の末尾）に従う: `paths` を持つ許可リストは、条件が `OR`（既定）なら `paths` だけを捨てる（残る条件が無ければ許可リストごと捨てる）。`AND` なら許可リストごと捨てる。
  - 前提: 設定を渡さないときの既定は今のまま組み込みの `pii` だけ（`scan.WithBuiltin`）。標準ルールは `useDefault = true` を書いた設定のときだけ効く。
  - 前提: 標準ルール集（v8.30.1）の全キーを B-176 が読めることは確かめた（`description`、`id`、`regex`、`keywords`、`entropy`、`secretGroup`、`path`、許可リストの `regexes`、`regexTarget`、`paths`、`stopwords`、`condition`。`required`・`commits` は使われていない）。版を上げたときに未対応のキーが現れたら、読み込みがキー名つきのエラーになる（黙って落とさない）ことをテストで保つ。
  - 前提: MIT のライセンス表示を、リポジトリの `THIRD_PARTY_LICENSES`（取得するファイルと同じ版のライセンス全文）に置き、README と、GoReleaser の配布物（`files`）に含める。
  - 前提: README の「Scanning for sensitive values」に、`useDefault`、取り込み方、タグ、更新の手順、標準ルールが DB 向けに `paths` を捨てることを書く。設計書 20 節の `useDefault` の記述（20.1 の表）も更新する。
- 結果: `internal/scan/default.go`（`parseDefault`、`dropAllowlistPaths`、`dropRulePaths`）、`default_on.go` / `default_off.go`（ビルドタグ `gitleaks_default`）、`builtin.go` の `applyExtend`（`useDefault`）、`scripts/fetch-gitleaks-config.sh`（版と SHA-256 を `Taskfile.yml` に固定。取得先は `internal/scan/gitleaks/`）。`task test` と `task lint` はタグなしとタグつきの両方、`task build` / `task install` / GoReleaser（`flags` と `before` のフック）はタグつき。レビューの指摘で、仕様に次の 3 点を足した（README と設計書 20.7 に書いた）: (1) 標準の全体の許可リストは標準のルールだけに付ける（`(?i)^true|false|null$` が `pii` の検出を消すため）。(2) 標準ルールのファイル向けの `path`（`\.php$` など）は捨てて正規表現を全列に当て、`path` だけの `pkcs12-file` は取り込まない（221 ルール。`disabledRules` で名指しても打ち間違いにしない）。(3) 「ルールが無い」エラーは、標準ルールを読めなかったときだけ抑える。
- 受け入れ条件:
  - [x] `gitleaks_default` タグつきのビルドで、`[extend] useDefault = true` が標準ルールを読み込み、利用者のルールを足せる（同じ `id` は利用者が優先）。タグなしのビルドは、`useDefault = true` を理由つきのエラーにし、それ以外は今と同じに動く（単体テスト。タグつきとタグなしの両方を `task` で通す）
  - [x] 標準の許可リストは `paths` が B-206 の方針で捨てられ（`OR` は `paths` だけ、`AND` は許可リストごと）、DB の列名に当たって検出を弱めない（単体テスト）
  - [x] 取得したファイルの SHA-256 が `Taskfile.yml` の値と違うとエラーになる。`task build` / `task snapshot` / コンテナ / CI がタグつきで通る
  - [x] 設定を渡さない `scan` の出力は変わらない（`pii` だけ）
  - [x] README、設計書 20 節、`THIRD_PARTY_LICENSES` を更新する

## B-206 [done|P2] スキャン: 許可リストが検出を取りこぼす 2 つの場合（`paths` と `regexTarget = "line"`）を決める
- 依存: B-176
- 概要: B-176 の許可リストは、gitleaks の形のまま次の 2 点で検出を弱めうる（B-176 のセキュリティレビューの指摘）。(1) `paths` を `DB.TABLE.COLUMN` に当てるので、標準の `[allowlist]` の `\.(?:…|pdf|bin|exe|…)$` のようなファイル向けの正規表現が、`bin`・`pdf` という名前の列を全ルールで許可してしまう。(2) `regexTarget = "line"` は値の全体に当てるので、複数行のセルでは、別の行に当たった許可が、本物の秘密の検出を消す。B-177（CLI への配線）と B-204（標準ルール集の同梱）より前に、対策（DB 向けに書き直した許可リストを同梱する、ファイル向けの `paths` を警告・拒否する、`line` を一致を含む行に絞るなど）を仕様で決める。R-204 の判断（値の全体）の見直しを含む。
- 仕様:
  - 調べて分かったこと（gitleaks v8.30.1 の標準 `gitleaks.toml`）: (1) 全体の `[allowlist]`（条件は既定の `OR`）の `paths` は、`gitleaks\.toml`、`\.(?:docx?|xlsx?|pdf|bin|…|exe|…)$`、`go\.(?:mod|sum|…)$`、`\.gem$` などのファイル向けの正規表現を持つ。`DB.TABLE.COLUMN` に当てると、列名が `bin`・`pdf`・`doc`・`exe`・`v2` などの列、`go` で終わる表の `sum` の列が、全ルールで許可される。(2) `regexTarget = "line"` は、標準では 2 つのルールの許可リストだけが使う（`--mount=type=secret,` などの正規表現、`.bb` ファイルの `AND` つき）。
  - **`line` の意味**（ユーザーが選択。R-204 の判断を変える）: 「行」を、一致の開始位置を含む行から、一致の終了位置を含む行まで（`\n` で区切る。`\r` は取り除かない。複数行にまたがる一致は、その全ての行）にする。gitleaks の「行」と同じ意味。`regex` を持たない（`path` だけの）ルールでは、値の全体のまま。`allowlist.allowed` に渡す `line` を、`Config.Scan` が一致ごとに作る。単一行のセルでは今と変わらない。設計書 20.2 と、台帳の R-204（見直した旨と、新しい意味）を更新する。
  - **`paths` の扱い**: 利用者が書く設定では、`paths` は `DB.TABLE.COLUMN` に当たる正規表現として今のまま（変えない）。設計書 20 節に、「ファイル向けの正規表現（gitleaks の標準の許可リストなど）をそのまま持ち込むと、列名に当たって検出を弱める」と書く。B-204 の標準ルール集の取り込みの方針も、この節に書く（B-204 はそれに従う）: 取り込むとき、`paths` を持つ許可リストは、条件が `OR` なら `paths` だけを捨て（残りが無ければ許可リストごと捨てる）、`AND` なら許可リストごと捨てる。`paths` を捨てる向きは、許可が減る＝検出が増える向きで、安全。`AND` の許可リストを `paths` なしで残すと許可が広がるので、残さない。
  - 前提: この項目では、B-204 の取り込みそのものは実装しない（B-204 は `[extend] useDefault` を読む項目）。実装するのは `line` の変更と、設計書・台帳の更新だけ。
- 結果: `internal/scan/scan.go` の `matchLines` が、一致の全体の最初のバイトを含む行から最後のバイトを含む行までを作り、`Config.Scan` が許可リストに渡す（`regex` を持たないルールは値の全体のまま）。末尾が `\n` の一致は、次の行を含めない。設計書 20.2 に `line` の新しい意味、20.2 の末尾に `paths` の扱いと B-204 の取り込みの方針を書き、台帳の R-204 に見直しを記した。B-204 の取り込みそのものは実装していない。
- 受け入れ条件:
  - [x] `regexTarget = "line"` の許可が、一致を含む行だけに当たる。複数行のセルで、別の行に当たった許可が、本物の秘密の検出を消さない（単体テスト）。複数行にまたがる一致は、全ての行を対象にする。単一行のセルと `path` だけのルールの結果は変わらない
  - [x] 設計書 20.2 と台帳の R-204 を新しい意味に更新し、20 節に、`paths` の扱いと、B-204 が標準ルール集を取り込む方針（上記）を書く

## B-223 [done|P2] git 世代: `--git-commit` と `--git-push` で、日次ブランチに世代を記録して push する（第 1 段階）
- 概要: 出力ディレクトリを git リポジトリとして使い、ダンプの成功後に、その日（UTC）の世代を `daily/YYYY-MM-DD` に記録し、`--git-push` で送る。世代は固定の空 root から切る（古い世代を消しても履歴が残らない）。設計書は `docs/superpowers/specs/2026-11-27-git-generations.md`、計画は `docs/superpowers/plans/2026-11-29-git-generations-stage1.md`。第 2 段階は B-224、B-225。
- 仕様:
  - 世代 = ブランチ（履歴の書き換えも force push もしない）。出力先は世代管理専用のリポジトリに限り、DB につなぐ前に検査する。
  - 記録は `git commit-tree` と `git update-ref`（フックと署名は効かない）。新しい日は内容が同じでも必ず世代を作り、同じ日の再実行は変更があるときだけ commit する。
  - 記録の後に `reflog expire` と `gc --aggressive --prune=now`。`--git-push` は、リモートに無い日次ブランチを force なしで送る。
- 受け入れ条件:
  - [x] `--git-commit` で、ダンプの成功後に `daily/YYYY-MM-DD`（UTC、実行の開始の日）へ記録し、全世代が同じ空 root から切られる
  - [x] ダンプの前（DB につなぐ前）に、別リポジトリの下・rebase 中・`user.name` なし・ref の衝突・リモートなしを検査する
  - [x] `--git-push` で、リモートに無い日次ブランチだけを force なしで送る
  - [x] git の処理の失敗は `ErrGeneration` で、ダンプは書かれたまま。`--strict-rules` で失敗した実行は世代にしない
  - [x] README の「Git generations」と「Failure handling」を同じ変更で更新する
- 結果: `internal/gitgen`（事前検査、記録、push）を足し、`dump.Run` とフラグ（`--git-commit`、`--git-message`、`--git-push`、`--git-remote`）につないだ。実機の `git`（2.47.3）で、`task test:integration`（MySQL 8.0 / 8.4）まで通した。計画にない追加として、`--file-mode` から `.git` の権限を導いた（`DirMode`）。最終レビューの指摘のうち、世代の日付を実行の開始時刻にすること、中断で git を SIGINT で止めることは直した。先送りした点は B-226、gc の負荷は B-227。

## B-224 [done|P2] git 世代: `--keep-daily N` で、保持数を超えた日次ブランチをローカルとリモートから消す（第 2 段階の 1）
- 依存: B-223
- 概要: 日次ブランチの保持数を指定でき、超えた古い世代がブランチごと消えて `gc` で容量が戻る。設計書（`docs/superpowers/specs/2026-11-27-git-generations.md`）の 6.5、7.2 の手順 6・8、9 節に従う。
- 仕様:
  - 設計書の 6.5 に従う。`--keep-daily N`（N は 1 以上。0 以下は使い方のエラー）は `--git-commit` が要る。管理対象（`^daily/\d{4}-\d{2}-\d{2}$`）のうち名前が新しい N 本を残し、残りを `git branch -D` で消す。今日のブランチは数に入る。本数で数える（ダンプの無い日があっても世代は減らない）。
  - 順序は、記録 → 削除 → `reflog expire` と `gc` → push → リモートの削除。新しい世代を送ってから、古い世代をリモートから消す（push に失敗したら、リモートの古い世代は消さない）。
  - リモートから消すのは、この実行でローカルから消したものだけ（ローカルに無いだけのリモートのブランチは消さない。新しいマシンの空のリポジトリがリモートの世代を全部消さないため）。消し残したものは `git push REMOTE --delete` で手で消す（README に書く）。
  - ログは `INFO` の `git branch removed`（`branch`）。
  - 前提: 利用者のブランチ・タグは、名前が管理対象に一致しない限り読むことも書くこともしない。
- 受け入れ条件:
  - [x] `--keep-daily` を `--git-commit` なしで指定、または 0 以下を指定すると使い方のエラーになる
  - [x] 保持数を超えた管理対象の日次ブランチだけが消え、利用者のブランチとタグは残る。消えた世代にしか無い blob が `gc` の後で到達できない
  - [x] ダンプの無い日があっても、残る世代が減らない（本数で数える）
  - [x] `--git-push` で、ローカルから消したブランチだけがリモートからも消え、push に失敗したときはリモートの古い世代が残る
  - [x] README の「Old generations」と「Failure handling」を同じ変更で更新する
- 結果: `internal/gitgen` に `Options.KeepDaily`、`Result.Removed`、`pruneDaily`、`DeleteRemote` を足し、`--keep-daily` を `dump.recordGeneration`（push の後に `DeleteRemote`）とフラグにつないだ。`task test:integration`（MySQL 8.0 / 8.4）まで通した。計画にない追加として、今日より後の日付の `daily/` ブランチがあって今日のブランチが消える対象に入るときは、何も消す前にエラーにする（時計が戻ったときに、古いブランチだけ消えて失敗するのを防ぐ）。`gc` や push の失敗でリモートに消し残した世代は、次の実行では消えない（仕様どおり。README に手で消す手順がある）。レビューで却下した指摘は `docs/review-decisions.md` の R-260、R-261。

## B-225 [done|P2] git 世代: `--keep-weekly M` で週次ブランチ（`weekly/YYYY-Www`）を作り、保持数を超えた週次を消す（第 2 段階の 2）
- 依存: B-224
- 概要: 日次より長く残す世代として、ISO 週ごとに 1 世代を残す。設計書の 6.4、6.5、7.2 の手順 5・8 に従う。
- 仕様:
  - 設計書の 6.4 に従う。`--keep-weekly M`（M は 1 以上）は `--git-commit` が要る。実行のたびに、今日の日次の先頭の tree を写した 1 コミット（`git commit-tree <tree> -p <root>`、日付と作成者は日次の先頭のもの）を作り、`weekly/<今日の ISO 年>-W<ISO 週>` をそれに向ける。週の最後のダンプがその週の世代として残る。曜日の設定は持たない。
  - 週次は、同じ週の途中の実行で作り直されるので、push は `+refs/heads/weekly/…:refs/heads/weekly/…` の force で送る（ツールが管理する名前に限る）。日次は force しない。リモートで `weekly/*` の force push を許す必要があることを README に書く。
  - `--keep-weekly` を指定したときだけ週次を作り、消す。`--keep-daily` だけなら週次は作らず、消さない。
  - `IsManagedBranch` に `^weekly/\d{4}-W\d{2}$` を足す。
- 受け入れ条件:
  - [x] 週次ブランチが、その週の最新の日次の tree を写した 1 コミット（親は root）として作られ、同じ週の次の実行で追いつく。ISO 年をまたぐ週（`2026-W53`、`2027-W01`）の名前が正しい
  - [x] M 本を超えた週次が消える。`--keep-daily` だけのときは週次に触れない
  - [x] `--git-push` で、週次が force で、日次が force なしで送られ、消した週次がリモートからも消える
  - [x] README（Git generations 節と Failure handling）を同じ変更で更新する

## B-226 [done|P3] git 世代: 第 1 段階の最終レビューで先送りした 5 点を直す
- 依存: B-223
- 概要: B-223 のコードレビューで Minor として先送りした、まれな環境での失敗と文言を直す。
- 仕様:
  - 前提: `.git` がファイルのリポジトリ（`--separate-git-dir`）は、`rev-parse --git-dir` / `--git-path` で扱う（`.git` をディレクトリと決め打ちしない）。扱えない場合は、事前検査で理由を挙げて拒む。
  - 前提: root コミットの作成で `i18n.commitEncoding` を UTF-8 に固定する（`-c i18n.commitEncoding=UTF-8`）。`RootCommit` は変えない。
  - 前提: 出力先がリポジトリの最上位かの判定は、パスの文字列比較でなく `os.SameFile` で行う（大文字小文字を区別しないファイルシステムで、正しい出力先を拒まない）。
  - 前提: `git push` と `git ls-remote` に `GIT_TERMINAL_PROMPT=0` を渡す（資格情報のプロンプトで無人の実行が止まらない）。
- 受け入れ条件:
  - [x] `.git` がファイルのリポジトリで、世代の記録が成功するか、事前検査が理由を挙げて拒む（テスト）
  - [x] `i18n.commitEncoding` が UTF-8 以外の設定でも、root のハッシュが `RootCommit` と一致する（テスト）
  - [x] 出力先の最上位の判定が `os.SameFile` で行われる（テスト）
  - [x] push が資格情報のプロンプトで止まらず（`GIT_TERMINAL_PROMPT=0`）、README の「the tool sets no git configuration」を、identity は設定しないが `core.autocrlf` は書く、という文言に直す
  - [x] `SIGTERM` で中断したあとに `.git/index.lock` が残らず、次の実行が成功することを、実際の `git` で確かめるテスト
- 結果: linked worktree は共有する git ディレクトリを書き換えるため、事前検査で拒む。submodule は専用の git ディレクトリを持つので通す（R-269）。

## B-233 [done|P2] 文字集合に割り当てのない符号の値を、読み出しで生のバイト列として持つ
- 概要: B-118（設計書 11 節）の救済の 1 つ目。`cp932` / `sjis` / `ujis` / `gbk` / `big5` などの列で、`utf8mb4` に往復できない値（割り当てのない符号。今は `?` になる）を、読み出しの `SELECT` で見分け、その値だけ生のバイト列（`HEX(CAST(col AS BINARY))`）を行に持たせる。出力は変えない（書き出しは B-234 と B-235）。
- 仕様:
  - 対象の文字集合: 実装の最初に、MySQL 8.4 の全文字集合（`information_schema.CHARACTER_SETS`）で往復の確認をする（1 バイトと 2〜3 バイトの全符号を `CONVERT(CONVERT(b USING utf8mb4) USING <文字集合>)` で比べる）。割り当てのない符号が出る文字集合だけを固定の一覧にして、コードに持ち、結果を設計書 11 節に書く。一覧にない列（`latin1`、`utf8` 系、`binary` など）は読み出しの SQL を変えない。
  - 行の値: `sqlvalue.Value` に、原文のバイト列と文字集合名を持つ別のフィールドを足し、新しいアクセサで取り出す。`Bytes()`、`Literal()`、`NewValue` の既存の動作は変えない（出力は変わらない）。原文を持つ値だけ、`internal/source/rows.go` の `encodeRow` / `decodeRow`（並べ替えの退避）にも原文を載せる。
  - `--mask-rules`: マスクの変換は今までどおり `?` を入力に受ける。変換が値を作り直せば（`NewValue`）原文は消え、`keep` のように値を変えない変換では残る。対象の列でも読み出しの SQL は同じ。
  - 前提: 文字集合は `internal/source/catalog.go` の `listColumns`（`columnRow`）で `information_schema.COLUMNS.CHARACTER_SET_NAME` を足して読む。`sqlvalue.Column` に文字集合の欄を足す。
  - 前提: 読み出しの SQL は `internal/source/rows.go` の `selectList` で組む。対象の列には、設計書 11 節の `CASE WHEN CONVERT(CONVERT(v USING utf8mb4) USING <cs>) COLLATE <cs>_bin = v COLLATE <cs>_bin THEN NULL ELSE HEX(CAST(v AS BINARY)) END` を、元の列の次に別名で足す。`eachRowOf` はその列を行の値の原文として読み、行の列の数は変えない。`v` が `NULL` でなく、この列が `NULL` でないときだけ原文を持つ。
  - 前提: MariaDB、MySQL 5.7 / 5.6 でも同じ SQL が通ることを `task test:integration:mariadb` / `mysql57` / `mysql56` で確かめる（通らない版は、その版だけ SQL を変えるか、対象から外して設計書に書く）。「Tested」にするのは、テストの裏が取れた組み合わせだけ。
- 受け入れ条件:
  - [x] 対象の文字集合の一覧を、全文字集合の往復の確認で決め、設計書 11 節に書く
  - [x] 往復できない値だけ生のバイト列が行に入り、ほかの値と、対象でない列の読み出しの SQL は変わらない（実機で確かめるテスト）。ダンプの出力はバイト単位で変わらない
  - [x] `--mask-rules` が値を変えた列は原文を持たず、`keep` の列は原文を持つ（単体テスト）。原文は並べ替えの退避を通っても残る
  - [x] 実装後に、`cp932` の列を持つ 4,000,000 行の表（設計書 11 節の測定と同じ形）で、ダンプ全体の時間を実装の前後で測り、設計書 11 節に書く。基準より 25% を超えて増えたら、ASCII だけの値の変換を飛ばす案（`CHAR_LENGTH(col) = LENGTH(col)` など）を試して測り直す
- 結果: Read path done: 22 character sets (round trip of every code on MySQL 8.4) get a check item and carry the original bytes. Output is byte-identical. The dump of a 4,000,000-row cp932 table takes +31% (5.82 s to 7.60 s), over the 25% line; the ASCII-skip variants were slower, so they were not adopted (design document section 11). Follow-up: B-238.

## B-234 [done|P2] `--target mysql` で、往復できない値を文字集合つきの 16 進リテラルで出力する
- 依存: B-233, B-244
- 概要: B-118 の救済の 2 つ目。B-233 で生のバイト列を持つ値は、`_cp932 X'8540'` のように文字集合つきの 16 進リテラルで書く。ほかの値と行は今までどおり。ログに表・列・件数を出す。復元で元のバイト列に戻ることを実機で確かめる（設計書 11 節の確認と同じ形）。
- 仕様:
  - 決定: ログは `INFO` を、表と列ごとに 1 件。DB・表・列・件数を出し、値は出さない（件数は、その列で原文を持っていた行の数）。`--jobs` によらず、表の順に出す（B-244 の方式。`writer.Warner` の `Warnings()` ではなく、`INFO` を返せる形にするか、`Warning` に水準を足すかは実装で決める。`WARN` にはしない）。
  - 決定: リテラルは `_<文字集合> X'<大文字の 16 進>'`（`sqlvalue.Value.Original()` が返す文字集合名とバイト列）。文字集合名は `information_schema` の名前（小文字）のまま。空のバイト列は原文を持たない（B-233 は NULL でない値に対してだけ持つ）ので出ない。
  - 決定: 並び（キーのない表）は B-233 の `appendSortKey`（`?` のリテラルに、原文のバイト列が続く）のままで、リテラルを書き換えた後の文字列順にはしない。README の「Row order」の「each row's output string」の記述を、この規則（原文を持つ値は、`?` のリテラルと原文で並ぶ）に合わせる。
  - 前提: 書くのは `internal/writer/mysql.go` が包む `internal/datafile` の行の組み立て。`INSERT` の区切りは、行の内容のハッシュ（`datafile`）で決まるので、リテラルの文字列が変わる行は区切りの判定も変わる。ほかの行の区切りは変わらない。ほかの値と行は今までどおりで、割り当てのある値と本物の `?` の出力は変えない。
  - 前提: `--target sqlite` / `postgres` はこの項目では変えない（B-235）。`--mask-rules` が値を作り直した列は原文を持たないので、`?` のまま（B-233 の決めたとおり）。`keep` の列は原文を持つので 16 進で出る。
  - 前提: 復元の確認は、`task test:integration`（MySQL 8.0 / 8.4）で、`cp932` / `sjis` / `ujis` / `gbk` / `big5` の列に、設計書 11 節の割り当てのないバイト列を入れた表をダンプし、同じサーバーに復元して、`CAST(col AS BINARY)` が元と一致することを確かめる。MariaDB / 5.7 / 5.6 は `task test:integration:mariadb` / `mysql57` / `mysql56` で確かめ、通らない版は README の「Compatibility」を変えず、設計書に書く（「Tested」にしない）。
- 受け入れ条件:
  - [x] ダンプを復元した表が、元の表と `CAST(col AS BINARY)` で一致する（`task test:integration` の MySQL 8.0 / 8.4）。割り当てのある値と本物の `?` の行は、今までと同じ出力
  - [x] 往復できない値は `_<文字集合> X'..'` で出て、`INFO` のログが DB・表・列・件数を示し、値を含まない。`--jobs` によらず同じ順で出る
  - [x] 出力が決定的で、キーのない表の並びと `INSERT` の区切りが上のとおりである（単体テスト）
  - [x] README の出力の形式の節と、「Row order」の記述を更新する
- 結果: `--target mysql` は、原文を持つ値を `_cp932 X8540` の形の 16 進リテラルで出す。`INFO` のログは表と列ごとに 1 件（件数つき、値なし）。`TestUnassignedCodesRoundTrip` が MySQL 8.0 / 8.4 / 5.7 / 5.6 と MariaDB 10.11 / 11.4 で通った（設計書 11 節に記録）。`Warning` に `Info` を足した。

## B-235 [done|P2] `--target sqlite` / `postgres` で、往復できない値をエラーにし、置き換えを指定できるようにする
- 依存: B-233, B-244
- 概要: B-118 の救済の 3 つ目。文字集合つきのリテラルを書けない `--target sqlite` / `postgres` は、B-233 で生のバイト列を持つ値を見つけたら、表・列・行のキーを示してエラーで止まる（`?` にして続けない）。利用者が明示する指定で、`?`（または `U+FFFD`）に置き換えて続けられる。置き換えた件数は警告に出す。
- 仕様:
  - 決定: フラグは値なしの `--replace-unmappable`。付けると、原文を持つ値を、今まで書いていた `?`（サーバーが返した値のまま）で書いて続ける。`U+FFFD` への置き換えは入れない（出力が今までと変わらず、`?` で足りるため）。`--target mysql` に付けても何も変わらない（B-234 が 16 進で出す）。使い方のエラーにするか、無視するかは実装で決め、README に書く。
  - 決定: 既定のエラーは、`table "DB.TABLE", column "COL", row key (id=..): the value has bytes that character set cp932 has no character for (the server returns "?"); --target sqlite cannot keep them. Use --target mysql, fix the data, or pass --replace-unmappable to write "?" instead` の趣旨。行のキーは `TableInfo.OrderBy` の列の値（キーがなければ、その表の何行目か）。原文のバイト列は載せない。
  - 決定: 置き換えたときの警告は `WARN` を、DB・表・列ごとに 1 件、件数つきで出す。`--jobs` によらず表の順（B-244 の方式）。
  - 前提: 検出は `internal/writer/sqlite.go` と `postgres.go` の `Write`（行の値の変換）で、`sqlvalue.Value.Original()` の `ok` を見る。エラーは `writeTable`（`internal/dump/dump.go`）の `writeErr` の経路に載り、一時ファイルは commit まで最終のパスに現れない（README の「Failure handling」の 2 つ目。「出力先に触る前」はこの意味）。
  - 前提: `--mask-rules` が値を作り直した列は原文を持たないので、エラーにも置き換えにもならない。
  - 前提: フラグは `cmd/mysqldance/main.go` の usage に足す（`help_test.go`）。PostgreSQL の確認は `task test:integration:postgres`（14〜18）。
- 受け入れ条件:
  - [x] 既定はエラーになり、表・列・行のキーを示し、出力先は変わらない（単体テストと、`task test:integration:postgres`）
  - [x] `--replace-unmappable` を付けると `?` で書いて続き、件数が `WARN`（DB・表・列・件数。値を含まない）に出る。`--jobs` によらず同じ順
  - [x] 原文を持たない行（割り当てのある値、本物の `?`）の出力は変わらない
  - [x] README の「Failure handling」節と、フラグの表を更新する
- 結果: `--replace-unmappable` を足した。`--target sqlite` / `postgres` は、原文を持つ値で表・列・行のキーを示してエラーになり、フラグで `?` に置き換えて続ける（DB・表・列ごとに WARN 1 件、件数つき）。`task test:integration` と `task test:integration:postgres`（14〜18）で確認した。

## B-244 [done|P2] `--jobs` で、書き出しの警告を表の順に出す
- 概要: `--jobs` が 2 以上のとき、`writeTable` が出す書き出しの警告（`writer.Warner`、例: sqlite の `-0`）と「table dumped」の行は、表が終わった順に出る。B-137 で読む順を推定行数の降順にしたので、この順序は推定行数で変わる。`jobs_determinism_test.go` は警告の順序が `--jobs 1` と一致することを求めているが、統合テストなので単体テストでは確かめられない。`writeTables` の後で、警告を表の順に出す。
- 仕様:
  - 決定: 書き出しの警告は表の順に出す。「table dumped」は進捗として終わった順のまま変えない（README の `table dumped` の記述が、すでに「the order the tables finish」と書いている）。
  - 決定: 失敗した実行では、書き出しの警告を出さない（その実行のエラーだけが報告される）。成功した実行だけが、全表を書き終えた後に表の順で出す。
  - 前提: 持ち方は、`internal/dump/dump.go` の `tableResult` に警告の列を足し、`writeTable` が `logWarning` を呼ぶ代わりにそこへ入れる。`writeTables` が `firstError` と `ctx.Err()` を確かめた後の、表を順に回すループ（`warnTableShortened` の前）で `logWarning` を呼ぶ。`writer.Warner` の `Warnings()` を読む位置（最後の失敗の点の後）は変えない。
  - 前提: `warnTableShortened` との前後は、表ごとに「書き出しの警告 → 短縮の警告」とする（今は書き出しの警告が先に出ているので、同じ順）。
  - 前提: B-234 / B-235 が足すログ（表・列ごとの件数）も、同じ経路で出す。
  - 前提: README の「Parallel reads」の記述（「The schema, the table list and the warnings are still read on the first connection, one table after another, so their order does not change」）に、書き出しの警告も表の順に出ることを足す。`table dumped` の記述は変えない。
  - 前提: `internal/dump/jobs_determinism_test.go`（統合テスト）が、`--jobs` 1 と 2 以上で警告の行の並びが同じことを求めている。単体テストでは、偽の `rowSource` と `Warner` を持つ偽のライタで、表の終わる順を逆にして（先の表が遅い）、警告が表の順に出ることを確かめる。
- 受け入れ条件:
  - [x] `--jobs` が 2 以上で、書き出しの警告が、表の終わる順によらず表の順に出る（単体テスト）
  - [x] 失敗した実行では、書き出しの警告が出ない（単体テスト）
  - [x] `jobs_determinism_test.go` が通り、`table dumped` の順序は変わらない
  - [x] README の「Parallel reads」を更新する
- 結果: 書き出しの警告は、DB の全表を書き終えた後に表の順で出す（`tableResult.warnings`）。失敗した実行（表の失敗、ファイル名の衝突）では出さない。

## B-250 [done|P2] `TestProgressRecordEveryInterval` が不安定なのを直す
- 概要: `internal/dump/progress_test.go` の `TestProgressRecordEveryInterval` は、`go test ./internal/dump -run TestProgressRecordEveryInterval -count=2000 -cpu 1,2 -race` で、`origin/main` でも落ちる（B-244 の PR の CI でも落ちた）。偽の時計の tick を送った後、`startProgress` のゴルーチンが記録を出すのを待たずに `p.end` と `addRows` が進むため、記録の行数や `running` が期待とずれる、または記録が欠けるとみられる。テストの側で、tick が処理されたことを待ってから次に進むようにする。
- 仕様:
  - 原因: `fakeClock.ticks` はバッファのないチャネルで、`fakeClock.tick` が返るのは、ゴルーチンが tick を受け取った時点。`report` が走っている間に、テスト側の `p.end` / `addRows` が進む。
  - 決定: 直すのはテストの同期だけ。`progress.go` は変えない。tick の処理の完了は `progress.go` の外から見えないので、記録を書いた合図（`recordWriter`）を待つ。
  - 決定: 同じ `fakeClock` を使う他のテストは、tick を 1 回送って `stop` するだけで、`stop` がゴルーチンを待つので、変えない（`fakeClock` のコメントにその理由を書く）。tick の間にテスト側が合計を変えるのは、このテストだけ。
- 受け入れ条件:
  - [x] `go test ./internal/dump -run 'TestProgress' -count=2000 -cpu 1,2 -race` が安定して通る
  - [x] `progress.go` は変わらない
  - [x] `task check` が通る
- 結果: テストの同期だけで直した（recordWriter で最初の記録を待つ）。-count=2000 -cpu 1,2 -race で通ることを確認。progress.go は変更なし。
