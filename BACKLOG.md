# Backlog

## B-127 [ready|P3] `--latin1-as-utf8` で `--target mysql` のスキーマを `utf8mb4` に書き換える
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
  - [ ] 8.0 / 8.4 で、指定した列の宣言が、3 つの形（句なし、`COLLATE` だけ、`CHARACTER SET latin1 COLLATE x`）のどれでも、14.5 の対応表のとおりに書き換わる。対応表にない `latin1` の照合順序はエラー
  - [ ] `DEFAULT` / `COMMENT` / `ENUM` / `SET` に非 ASCII がある列は、エラーになる（出力先は変わらない）
  - [ ] 書き換える列を直接または別の生成列を通して参照する `latin1` の生成列があると、エラーになる（出力先は変わらない）
  - [ ] 片側の列だけが書き換わる外部キーと、書き換える子の列の参照先がダンプに含まれない外部キーは、エラーになる（出力先は変わらない）。両側を指定すると、ダンプして復元できる
  - [ ] 8.0 / 8.4 以外（5.7 / 5.6 / MariaDB / TiDB、8.1〜8.3、9.x）で、このフラグと `--target mysql` の組み合わせは、出力先に触る前にエラーになる（単体テスト）
  - [ ] 8.0 / 8.4 の統合テストで、ダンプして 8.4 に復元した指定の列の値（`HEX`）と照合順序（`information_schema`）が正しく、指定していない `latin1` の列はバイト単位で元のまま
  - [ ] 指定のないとき、出力は 1 バイトも変わらない。`--target sqlite` / `postgres` のスキーマも変わらない
  - [ ] B-126 が入れた「`--target mysql` との組み合わせはエラー」を、`main.go` と `Run` の両方で外す（版の判定に置き換える）
  - [ ] README（「The output」の節と `--latin1-as-utf8` の行。照合順序の対応、一意キーの一致の規則と `VARCHAR` の長さの上限が変わりうること、生成列と外部キーのエラー、対応する版）と設計書 14.5 / 14.8 を更新する

## B-128 [todo|P3] `mysqldance check` に `latin1` の列の UTF-8 の検出（C12）を足す
- 依存: B-245, B-126
- 概要: 設計書 13.9 の 5、14.7 の 4。`latin1` の列で非 ASCII を含むものを、14.4 の集計問い合わせで 4 つに分類して報告し、`--latin1-as-utf8` を推奨する。
- 受け入れ条件:
  - [ ] 14.4 の 4 つの分類が、13.4 の C12 の重大度で報告される
  - [ ] 非 ASCII のない列は何も出さない
  - [ ] `--no-scan`（B-248）があれば、それに従って省かれる。無ければ常に実行する
  - [ ] README の `check` の節を更新する

## B-132 [ready|P3] `--summary` と `--summary-format` を足す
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
  - [ ] `--summary` で 15.3 の表が標準出力に出て、`--summary-format json` で JSON Lines になる。`--summary-format` だけの指定と、不正な値は使い方のエラー
  - [ ] 変更のない実行でも合計の行が出る。`exact` が偽の数に `>=` が付く
  - [ ] 失敗した実行（commit の前の失敗を含む）では要約が出ない
  - [ ] 付けない実行では、標準出力に何も出ない
  - [ ] 標準出力への書き込みの失敗は、標準エラー出力にエラーを出して終了コード 1 にし、出力ディレクトリは新しい状態のまま（単体テスト）
  - [ ] README の使い方と「Failure handling」を更新し、`--version` 以外で標準出力を使うことを書く

## B-155 [todo|P3] DuckDB 向けの出力（`--target duckdb`）を実装する
- 依存: B-075, B-256
- 概要: B-072 の調査（設計書 11 節）で、`--target postgres` の出力は DuckDB 2.0.0 に通らず、`bytea`（`'\x00FF41'`）が黙って別のバイト列になる。`--target sqlite` も 4 点で通らない。PostgreSQL 向けの writer を基に、DuckDB 向けの writer を足すかを、B-075（CSV / Parquet）の結果を見て決める。足す場合の変更点は設計書の方針（案）の (a)〜(d)。

## B-156 [todo|P3] ClickHouse 向けの出力（`--target clickhouse`）を実装する
- 依存: B-075, B-256
- 概要: B-073 の調査（設計書 11 節）で、`--target mysql` の出力は、型を直し、`0x...` を `unhex('...')` にすれば ClickHouse に入り、値も一致した。ただし ClickHouse は、範囲を超えた整数（`Int64` に `18446744073709551615` で `-1`）、`Bool` の `2`、ゼロ日付、`\Z` を、エラーにせず別の値にする。専用の writer を足すかを、B-075（CSV / Parquet）の結果を見て決める。足す場合の変更点は設計書の方針（案）の (a)〜(d)。

## B-157 [ready|P3] Cloudflare D1 に復元できる出力（`--target d1`）を設計する
- 依存: B-076
- 概要: B-076 の調査（設計書 11 節）で、`--target sqlite` の出力は libSQL にはそのまま通ったが、ローカルの `wrangler` の D1 には、`BEGIN` / `COMMIT` の拒否と、外部キーの常時検査（`PRAGMA foreign_keys=OFF` が効かない）で、そのままでは通らなかった。スキーマとデータを 1 つのファイルにつなぎ、`BEGIN` / `COMMIT` / `PRAGMA foreign_keys` を除き、先頭に `PRAGMA defer_foreign_keys=on` を足せば、全行が一致した。これを出力の形として持つかを決める。決める前に、実サービスの D1 の制限（1 文の長さの上限、`wrangler d1 execute --file` の大きさの上限）を確かめる。
- 仕様:
  - 決定: 出力の形は `--target d1` を `--target sqlite` とは別に足す案にする（`sqlite` のオプションにはしない）。`sqlite` の writer を基に、スキーマとデータを 1 つのファイルにつなぎ、`BEGIN` / `COMMIT` / `PRAGMA foreign_keys` を除き、先頭に `PRAGMA defer_foreign_keys=on` を足す。
  - 決定: `INSERT` は 1 文を 100,000 バイト未満で区切る。区切りは行の内容だけで決める（差分の局所性。件数や位置で決めない）。1 行だけで 1 文の上限を超える行（`BLOB` など）は、黙って落とさずエラーにする（1 行の上限は 2,000,000 バイト）。
  - 前提: 上限は Cloudflare のドキュメント（`https://developers.cloudflare.com/d1/platform/limits/`、2026-12-01 に確認）で、1 文 100,000 バイト、1 文字列・`BLOB`・1 行 2,000,000 バイト、`wrangler d1 execute --file` は 5 GiB、1 問い合わせ 30 秒。実サービス（`--remote`）では試さない。これらを設計書に書く。
  - 前提: コードは変えない。記録は設計書の新しい節（末尾）。11 節の B-076 の記録（`wrangler` のローカルの D1 の結果）を参照する。実装は、案を見てから別項目にする。
- 受け入れ条件:
  - [ ] 1 文の長さ・ファイルの大きさ・1 行の大きさの上限を、ドキュメントの出典と確認日つきで設計書に記録する
  - [ ] `--target d1` の出力の形（ファイル名、1 ファイルへのつなぎ方、`PRAGMA`、`INSERT` の区切りの規則、上限を超える行のエラー）と、`sqlite` との差を設計書に書く
  - [ ] 実装を別項目に分ける案（writer、`--rows-per-file` との関係、README、`wrangler` での確認）を設計書に書く

## B-158 [ready|P3] MySQL 5.5.3 以降に対応する
- 依存: B-080
- 概要: B-080 の調査結果（設計書 11 節）に基づき、`dialectFor` の拒否を 5.5 まで緩め、5.5 は 5.7 向けの `dialect`（`mysql57`）をそのまま使う（B-095 と同じ形）。`dialect` の中身は変えない。確認した版は 5.5.62 だけで、5.5.3 より前は `utf8mb4` がなく実機もないので、対応せず拒否のままにする。5.5.62 は TLS 1.0 までなので、暗号化してつなぐ手段は B-082 の結論による。
- 仕様:
  - 前提: `internal/source/dialect.go` の `dialectFor` は今、`fmt.Sscanf(version, "%d.%d", ...)` で 5.6 / 5.7 を `mysql57` にし、それ以外の 5 系を拒否する。5.5 の判定には 3 つ目の数（パッチ）が要るので、`%d.%d.%d` で読む。パッチが読めない版の文字列は、5.5 としては拒否する。
  - 前提: B-159（TLS の下限を下げるフラグ）はこの項目の時点で未実装。README の 5.5 の注意は、平文（`--ssl-mode disabled`）でしかつながらないことを書く。B-159 が先に入っていれば、そのフラグでつなげる案内に書き換える（設計書 18.6）。
  - 前提: `mysqldance check` の 5.5 での動作（`START TRANSACTION READ ONLY` がない。設計書 11 節の B-080）は、この項目の対象外。README の 5.5 の注意に「`check` は確かめていない」と書く。
  - 前提: 統合テストは、`mysql:5.5`（`--platform linux/amd64`、`--ssl-mode disabled`）の専用タスク `task test:integration:mysql55`（`Taskfile.yml` の `mysql56` / `mysql57` に倣う）。`task test:integration` の既定には入れない。既存の `mysql56` / `mysql57` が落ちるテストがある（設計書 14.8）ので、新しいタスクは 5.5 で通るものだけを対象にし、通らないテストは skip の理由を書く。
- 受け入れ条件:
  - [ ] `dialectFor` が 5.5.3 以降の 5.5 を `mysql57` にし、5.5.3 より前と 5.4 以前は拒否のまま。拒否のメッセージを版に合わせる。`dialect` 以外のコードにバージョン固有の分岐を入れない
  - [ ] 5.5.62 の実機で統合テストが通る（`mysql:5.5`、`--platform linux/amd64`、`--ssl-mode disabled` の専用タスク。`task test:integration` の既定には含めない）
  - [ ] 5.5 の出力（`--target mysql`）を新しい 8.4 と MariaDB に復元して、行数と値が一致する往復テストがある（ゼロ日付、暗黙の `TIMESTAMP` の既定値、日本語を含む）
  - [ ] README の対象バージョンと、5.5 の注意（確認した版が 5.5.62 だけであること、TLS を使えず平文になること、`--ssl-mode preferred` と `required` は `unexpected EOF` で失敗すること）、「Compatibility」の表を更新する

## B-159 [ready|P3] `--tls-min-version` と `--tls-legacy-ciphers` を足して、古いサーバーに TLS でつなげるようにする
- 依存: B-082
- 概要: 設計書 18 節（B-082）の案どおり、TLS の下限（既定 1.2）を下げる `--tls-min-version` と、RSA 鍵交換のスイートを足す `--tls-legacy-ciphers`（既定は偽）を足す。`GODEBUG` に頼らず、5.5.62 と 5.7.21 と 5.7.44 に TLS でつなげる。
- 仕様:
  - 決定: 設計書 18.4 のとおり、2 つの独立したフラグ。`--tls-min-version` は `1.0` / `1.1` / `1.2` / `1.3`（既定 `1.2`）、`--tls-legacy-ciphers` は真偽値（既定は偽。足すスイートは 18.4 の 5 つで、3DES と RC4 は足さない）。版を下げても暗号スイートは自動で足さない。失敗時に版やスイートを下げて再試行しない。
  - 決定: 不正な版の値は使い方のエラー。`--ssl-mode disabled`、と、Unix ソケットでの `preferred`（TLS を使わない）との組み合わせは、起動時にエラー（`ValidateSSL` の流儀）。
  - 前提: 反映先は `internal/source/tls.go` の `tlsConfig` の 4 か所の `MinVersion: tls.VersionTLS12`（`preferred`、`verify-identity`、`verify-ca` / CA 付き `required`、CA なし `required`）。`Config`（`ValidateSSL` の持ち主）に 2 つの欄を足す。
  - 前提: 警告の文面は 18.4 の案を使い、`slog.Warn` を 1 回出す（どちらかが既定から変わったとき）。ハンドシェイクの失敗のヒントは、フラグを指定していないときの TLS の失敗に 1 行足す。対象のエラー（`unexpected EOF` など）は実装で実機の結果から決め、原因を断定せず両方の案を挙げる。
  - 前提: 5.5.62 の実機確認は、B-158 の `task test:integration:mysql55` があればそれを使う。無ければ 5.5.62 は確かめず、5.7.21 と 5.7.44 だけを確かめて、5.5 は B-158 に回す（この項目の受け入れ条件の 5.5.62 は B-158 が先に入った場合のみ）。5.7.21 / 5.7.44 は `task test:integration:mysql57` を基にし、今の `GODEBUG=tlsrsakex=1` をフラグに置き換える。
- 受け入れ条件:
  - [ ] 2 つのフラグを `tls.go` の 4 か所に反映し、`--ssl-mode disabled` と、Unix ソケットの `preferred` との組み合わせを起動時に拒否する（単体テスト）
  - [ ] 既定のままのときの挙動が今と変わらない（単体テスト）。どちらかが既定から変わったとき、`slog.Warn` を 1 回出す。ハンドシェイクの失敗のヒントを足す
  - [ ] 5.7.21、5.7.44 の実機（B-158 が入っていれば 5.5.62 も）で、`GODEBUG` なしで TLS の上のダンプが通る（専用タスクの統合テスト。`verify-ca` も含める）
  - [ ] README（フラグの表、TLS の節の警告、5.7 の `GODEBUG` の注意）と「Compatibility」の表を更新する

## B-160 [ready|P3] `--compress gzip` で各出力ファイルを `*.sql.gz` にする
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
  - [ ] 書き込みの後に gzip を閉じてから sync と commit を行い、失敗時に途切れた `.sql.gz` が最終の名前に出ない（単体テスト）
  - [ ] 展開した内容が `--compress none` とバイト単位で一致し、同じバイナリで 2 回作った圧縮後の出力も一致する。`--compress` を切り替えた再実行で、前回の別形式のファイルが消える
  - [ ] MySQL 8.4 と MariaDB に `*.sql.gz` を復元して、行数と値が一致する（統合テスト）
  - [ ] 使い方のエラー（`--git-commit`、`--archive`、B-132 が入っていれば `--summary` との同時指定）が出て、何も読む前に止まる
  - [ ] README（フラグ、決定性の保証の範囲、`IsOwned` の変更、`--git-commit` との併用不可）を更新する

## B-161 [ready|P3] `--archive tar` で出力を 1 つの tar にまとめる
- 依存: B-085
- 概要: 設計書 19 節（B-085）の案どおり、`--archive tar` で出力を 1 つの tar にまとめる（`-o` はそのファイルのパス）。表ごとのファイルを一時ファイルに書き、commit のときに名前の順で tar にして、1 回の `rename` で置き換える。一時ファイルの掃除とロックは、アーカイブごとに分ける（共用の置き場で他の実行の一時ファイルを消さない）。
- 仕様:
  - 決定: フラグは `--archive none|tar`（既定 `none`。出力は今と変わらない）。`-o` はアーカイブのファイルのパス。中のファイル名は今のファイル名と同じで、ディレクトリの接頭辞を付けない。`--file-mode` を指定すればその値を `Mode` にし、なければ `0644`。
  - 決定: `--git-commit`、`--compress`（B-160）、`--summary`（B-132）との同時指定は使い方のエラー。`.tar.gz` と zip は積まない。
  - 決定: `-o` が既存のディレクトリのとき、または `--archive` なしで `-o` が通常のファイルのときは、何も読む前に使い方のエラーにする（ディレクトリを消して置き換えない）。
  - 前提: 今の掃除とロックは `internal/dump/dump.go` の `sweepTemps`（`.mysqldance-*.tmp`、`tmpPrefix`）と `internal/dump/lock.go` の `lockFileName`（`.mysqldance.lock`）で、どちらも出力ディレクトリ単位。アーカイブでは、一時ファイルの名前または一時のディレクトリをアーカイブごとにして、掃除の対象をそのアーカイブのものだけにする。ロックは `<アーカイブのパス>.lock`（`*.tar` でない名前）。
  - 前提: tar への書き込みは commit のときに、名前の順（バイト順）で行う。`rename` は 1 回で、一時ファイルはアーカイブと同じファイルシステムに置く。必要なディスクは、設計書 19.8 (2) のとおり。
- 受け入れ条件:
  - [ ] 名前の順、`ModTime`、`Uid` / `Gid`、`Uname` / `Gname`、`Mode`、`Format` を固定し、同じバイナリで 2 回作った tar が一致する。展開した内容が通常の出力と一致する（単体テスト）
  - [ ] 失敗と `SIGINT` / `SIGTERM` のとき、前回の tar が完全なまま残る。`-o` がディレクトリのとき、または `--archive` なしで通常のファイルのときは、何も読む前にエラーにする
  - [ ] 一時ファイルの掃除とロックがアーカイブごとで、同じ置き場の別のアーカイブの実行を妨げない
  - [ ] 使い方のエラー（`--git-commit`、`--compress`、B-132 が入っていれば `--summary` との同時指定、`-o` の種類の不一致）が、何も読む前に出る
  - [ ] README（フラグ、「Failure handling」、`/docker-entrypoint-initdb.d` に tar を置かない注意）を更新する

## B-162 [ready|P3] トリガー・ルーチン・イベントの本体にある `mysql` クライアントのコマンド（`\!` など）を、出力時に拒否する
- 依存: B-086
- 概要: B-086 の確認で、本体の行の途中や継続行の行頭にある `\!` が、復元時に `mysql` クライアントのシェル実行として動くと分かった（先頭のサンドボックス行は、8.0 / 8.4 / 5.7 のクライアントに効かない）。今の検査は `DELIMITER` で始まる行だけ。引用符とコメントの外の `\` コマンドを `writeDelimited` の経路で拒否するか、復元側の設定（`--system-command=OFF`）を README で求めるかを決める。設計書 11 節。
- 仕様:
  - 決定: 出力時に拒否する。トリガー・ルーチン・イベントの本体のうち、引用符とコメントの外に `\` がある本体をエラーにする（本体の名前を示し、本体の中身は含めない）。`\N`（NULL）も `\` なので拒否に含める（安全側。偽陽性は README に書く）。README に `mysql --system-command=OFF` の案内は足さない。
  - 決定: 本体の読み方は、`mysql` クライアントの字句規則に合わせる。`'` `"` `` ` `` の中は `\` を含めて読み飛ばす（`sql_mode` に関わらず `\` でエスケープされると読む。`NO_BACKSLASH_ESCAPES` の本体との食い違いで、クライアントとサーバーの読みがずれる本体は、拒否する側に倒す）。`/* ... */`、`-- `（行末まで）、`#`（行末まで）の中も読み飛ばす。その外にある `\` を見つけたらエラー。
  - 前提: 今の検査は `internal/schemafile/triggers.go` の `hasDelimiterLine`（行頭の `DELIMITER` だけ）で、`triggers.go` / `routines.go` / `events.go` が `writeDelimited` の前に呼ぶ。同じ位置で、新しい検査を 3 種類に効かせる。`DELIMITER` の検査は残す。テーブル・ビュー・データのファイルの出力は 1 バイトも変えない。
  - 前提: 実機の根拠は設計書 11 節の B-086 の記録（8.0.46 / 8.4.13 / 5.7.44 のクライアントで、行の途中と継続行の行頭の `\!` は動き、コメントと文字列の中は動かない）。実装のテストは、その 4 つの形と、`'\''`・`"\""`・`` `\` ``・`/* \! */`・`-- \!`・`# \!` の中の `\` が拒否されないことを押さえる。実クライアントで `\!` が動かないことの再確認（8.4）を統合テストに 1 つ入れる。
  - 前提: 失敗は出力先に触る前ではなく、今の `DELIMITER` の検査と同じ段階（スキーマを書くとき。commit の前の失敗。README の「Failure handling」）で出す。
- 受け入れ条件:
  - [ ] 本体の行の途中と継続行の行頭の `\!`（と、ほかの `\` コマンド）が、3 種類のどれでもエラーになり、前回のダンプが残る
  - [ ] 引用符とコメントの中の `\` は拒否されない（単体テスト）。`DELIMITER` の検査は今のまま
  - [ ] エラーに本体の中身が含まれない
  - [ ] README のトリガー・ルーチン・イベントの節に、拒否する条件（`\N` を含む）を書き、設計書 11 節の B-086 の「別の方法」を更新する

## B-163 [ready|P3] PostgreSQL 向けの出力で、63 バイトを超える名前のテーブル・列・別名を読むビューを、短縮後の名前で出力する
- 依存: B-098, B-099
- 概要: B-098 / B-099 でテーブル名と列名は SQL の中で短縮されるが、`pgDialect.ident`（`internal/writer/postgresview.go`）は 63 バイトを超える識別子を一律に拒否するので、それらを読むビューは「the name ... is over PostgreSQL's limit」の警告つきで出力されない。ビューの中の識別子を `pgShortName` で短縮後の名前に書き換えて出力する。B-098 / B-099 のコードレビューで出た範囲外の指摘（旧 B-164 を統合した）。
- 仕様:
  - 決定: テーブル名・列名・別名・ビュー自身の名前は、`ident` が種類を区別できない（トークンの綴りだけを受ける）ので、同じ変更でまとめて扱う。63 バイトを超える識別子は `pgShortName`（`internal/writer/postgres.go`）で短縮して出力し、拒否はやめる。
  - 前提: `pgShortName` は名前だけから決まる純関数（SHA-256 の先頭 4 バイト）で、`WriteSchema` が表・列ごとに衝突を調べて衝突はエラーにする。ビューの中の識別子も同じ関数を通せば、`CREATE TABLE` の名前と一致する。`pgDialect.ident` は `sqliteview.go` の `viewDialect.ident` の PostgreSQL 版で、呼び出し元は `sqliteview.go` の 2 か所（ビューの名前と、本体のトークン）。SQLite 向け（`ident` が素通し）の出力は変えない。
  - 前提: 短縮した識別子を持つビューは、短縮した元の名前と短縮後の名前を含む注意（`convertView` の `caution`）を 1 件出す。決定的な文字列にする（トークンの出現順）。
  - 前提: 別名の短縮は、ビューの出力列の名前を変える。ほかのビューが同じ列を参照しても、同じ関数を通るので一致する。2 つの長い別名が短縮後に同じになることは、ハッシュの接尾辞が別なので起きない（起きたら、衝突はエラーにして出力しない）。
  - 前提: 統合テストは `task test:integration:postgres`。63 バイトを超える名前の表・列・別名を読むビューを、データごと復元して中身を比べる（B-098 / B-099 のテストの形）。
- 受け入れ条件:
  - [ ] 63 バイトを超えるテーブル名・列名・別名・ビュー名を含むビューが、短縮後の名前で出力され、警告「the name ... is over PostgreSQL's limit」が出ない（単体テスト）。63 バイト以内の名前の出力は 1 バイトも変わらない
  - [ ] 短縮したビューに注意が 1 件出て、文言が決定的
  - [ ] PostgreSQL の実機（14〜18）で、長い名前の表・列を読むビューを復元して、行が一致する（統合テスト）
  - [ ] README のビューの節を更新する

## B-173 [ready|P3] マスク: 数値を決定的にずらす変換（`shift_number`）
- 依存: B-166
- 概要: 数値に ±n% のノイズを足し、分布は近いまま実値を隠す。同じ元の値は同じ値になる。日付のずらし（`by: <列>`）は B-257 に分けた。UNIQUE の列には使えない（B-168 の検出に任せる）。
- 仕様:
  - 決定: 変換名は `shift_number`、引数は `percent`（必須。0 より大きく 100 以下の数。YAML の整数または小数）。出力は `元の値 × (1 + r)`（`r` は `-percent/100` 以上 `percent/100` 以下）で、`r` は `HMAC-SHA256(key, 元の値のテキスト)` から決める。同じ値は、表・列・行が違っても同じ値になる（`hash_keep_shape` と同じく、鍵は変換だけのもの。`domain` は付けない）。
  - 決定: 対象の型は整数（`TINYINT`〜`BIGINT`。`UNSIGNED` を考慮）、`DECIMAL(M,D)`、`FLOAT`、`DOUBLE`。整数は四捨五入して整数にし、`DECIMAL` は `D` 桁に四捨五入する。結果が型の範囲や `M` 桁に収まらないときは、範囲を超えた値を黙って丸めずエラーにする（行の値は含めない）。元の値が 0 のときは 0 のまま（割合では動かせない。README に書く）。NULL は NULL のまま。符号は変えない（負の値は負のまま）。
  - 決定: キーの列の制限は `hash_keep_shape` と同じ（`BreaksKeys: true`。`OrderBy` の列・UNIQUE の列・外部キーの列には、既存の検査に従う）。`domain` / `when` / `on_null` / `on_collision` は、`hash_email` と同じく、この変換では「付けるとエラー」。JSON のパスの下では使えない（この版では）。
  - 前提: 変換の登録は `internal/mask/fixed.go` の `DefaultRegistry` と `internal/mask/registry.go` の `Register`。`Version: 1`、`NeedsSalt: true`、鍵は `internal/mask/transform.go` の `DeriveKey(salt, "shift_number", 1)`。計算は十進の厳密な演算（`math/big` など）で行い、`float64` で桁を落とさない（`DECIMAL(30,10)` の桁を保つ）。`FLOAT` / `DOUBLE` は `float64` で計算してよいが、結果が有限でなければエラー。
  - 前提: 性能は `internal/maskbench` に数値の変換を足して測り、設計書 `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` の目標に収まるかを確かめる。
- 受け入れ条件:
  - [ ] `shift_number` が登録され、数値型だけに使える。それ以外の型、`percent` の範囲外・欠落、salt なしは、ダンプの前にエラー（単体テスト）
  - [ ] 同じ値は同じ値に、salt や `Version` が違えば別の値になる。結果は元の値の ±`percent`% に入り、整数は整数、`DECIMAL` は `D` 桁のまま。0 は 0、NULL は NULL。型の範囲を超える結果はエラーで、エラーに値が出ない（単体テスト）
  - [ ] `--target mysql` / `sqlite` / `postgres` の全てで効き、`--jobs 1` と `--jobs 2` を含む 2 回の実行で全ファイルがバイト一致する。MySQL に復元して、変換した列だけが変わる（統合テスト）
  - [ ] README の「Masking rows」に、変換、0 が動かないこと、値の分布の近さと引き換えに漏れる情報（元の値の ±n% の範囲）を書く

## B-257 [todo|P3] マスク: 日付を決定的にずらす変換（`shift_date`、`by: <列>`）
- 依存: B-173
- 概要: 日付・日時を決定的なオフセットでずらす。`by: <列>` を指定すると、同じ利用者などの日付を同じだけずらせる（登録・注文・解約の間隔を保つため）。`by` はほかの列を読むので、行の入力（`mask.Input.Row`）の使い方と、`by` の列が NULL のときの扱いを決める。UNIQUE の列には使えない（B-168 の検出に任せる）。B-173 から分けた。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。ずらす幅の引数、型ごとの範囲検査（`DATE` / `DATETIME` / `TIMESTAMP` / `TIME` / `YEAR`）、`by` の列の扱い、`derive` との順序を決める

## B-174 [ready|P3] マスク: 値の一部だけを残す変換（下 4 桁、メールのドメインなど）
- 依存: B-167
- 概要: カード番号の下 4 桁やメールアドレスのドメインを残し、残りを B-167 の方式で置き換える。
- 仕様:
  - 決定: 変換名は `hash_keep_part`。引数は `keep_first`（整数、0 以上）、`keep_last`（整数、0 以上）、`keep_domain`（真偽値。最後の `@` から後ろを残す）。少なくとも 1 つは必須で、全部 0 または偽はエラー。`keep_domain` と `keep_first` / `keep_last` は組み合わせられる。
  - 決定: 残す部分以外は、`hash_keep_shape` と同じ文字クラスの規則（`internal/mask/shape.go`）で置き換える。置き換える範囲だけを `HMAC-SHA256(key, 値の全体)` から決める（残す部分が同じで残りが違う値は別の出力になる。鍵は変換だけのもの）。文字数とバイト長は元と同じ。
  - 決定: 値が短くて、残す部分だけで全体になる（文字数が `keep_first + keep_last` 以下）ときは、何も残さず全体を置き換える（黙って素通しにしない。README に書く）。`keep_domain` で `@` が無い値はエラー（`hash_email` と同じ。値は含めない）。`keep_first` / `keep_last` は文字単位（UTF-8 の文字）で数える。
  - 決定: 対象の型、キーの列の制限、`domain` / `when` / `on_null` / `on_collision` と JSON のパスの扱い、不正な UTF-8 と文字集合のエラーは、`hash_keep_shape` と同じ（`BreaksKeys: true`、`NeedsSalt: true`）。
  - 前提: 登録は `internal/mask/fixed.go` の `DefaultRegistry`。置き換えの本体は `shape.go` の `shapeState` を使い回し、鍵は `DeriveKey(salt, "hash_keep_part", 1)`。残した部分は出力に平文で残るので、README の「What is not masked」にも書く（下 4 桁・ドメインは漏れる）。
- 受け入れ条件:
  - [ ] `hash_keep_part` が登録され、文字列型だけに使える。引数の欠落・全部 0・負の値・salt なしは、ダンプの前にエラー（単体テスト）
  - [ ] 下 4 桁（`keep_last: 4`）と `keep_domain` で、残す部分がそのまま、残りが同じ文字クラスで置き換わり、文字数とバイト長が元と同じ。短い値は全体が置き換わる。`@` の無い値は `keep_domain` でエラー（単体テスト）
  - [ ] 全 `--target` と `--jobs 1` / `2` で全ファイルがバイト一致する。MySQL に復元して、`CHAR(n)` / `VARCHAR(n)` に収まり、変換した列だけが変わる（統合テスト）
  - [ ] README の「Masking rows」に、変換、残す部分が漏れること、短い値の扱いを書く

## B-175 [ready|P3] マスク: 出力にマスク済みであることを示す目印を入れる
- 依存: B-166
- 概要: マスクして出力したファイルに、マスク済みであることと、ルールファイルのハッシュと salt の指紋（`HMAC(salt, 固定文字列)` の先頭数バイト。salt そのものは含めない）を示すコメントを入れ、本番の生データとの取り違えを防ぐ。出力先に前回のダンプがあり、指紋が違うときは、全行が変わる旨を警告する。決定性は保つ。
- 仕様:
  - 決定: 目印は `--mask-rules` を付けた実行だけに入れる。付けない実行の出力は 1 バイトも変わらない。形は 1 行のコメント `-- mysqldance: masked rules=<ルールファイルのバイト列の SHA-256 の先頭 8 バイトの 16 進> salt=<指紋>`。指紋は `HMAC-SHA256(salt, "mysqldance/mask/fingerprint")` の先頭 4 バイトの 16 進。salt を使う変換が無く salt が渡されていないときは `salt=none`。
  - 決定: 目印は、出力する全ファイル（スキーマ、データ、ビュー、トリガー、ルーチン、イベント、制約）の先頭、ヘッダーの直後に入れる。`--target mysql` / `sqlite` / `postgres` の全てで入れる。時刻や乱数を含めない（決定性）。
  - 決定: 出力先に前回のダンプがあり、前回の目印が違う（前回に目印が無い場合を含む）ときは、`slog.Warn` を 1 回出す（「全ての行が変わる」旨。前回と今回の指紋を含めてよい。値は出さない）。比べるのは、各データベースの前回のスキーマのファイルの先頭の目印。失敗にはしない。前回のファイルが読めない・無いときは、警告も出さない。
  - 前提: ヘッダーを作る関数は `internal/datafile/datafile.go` の `Header` / `HeaderSettings` / `HeaderUse` と、それを呼ぶ `internal/schemafile/schemafile.go` と `triggers.go`、`internal/writer/mysql.go`。`sqlite` と `postgres` の writer のヘッダーは、実装の最初に `rg` で全部の作り手を洗い出し、漏れのないことを単体テストで確かめる（全ファイルに目印がある）。目印の文字列は `Options`（`internal/dump`）か writer の設定から渡す。
  - 前提: ルールファイルのバイト列は、`internal/mask/rules.go` が読むときのファイルの内容をそのまま使う（コメントの違いでもハッシュは変わる。`scan_replace` の設定ファイルは含めない。README に書く）。
  - 前提: `docs/superpowers/specs/` の設計書に「目印は秘密を漏らさない」根拠（8 バイトのハッシュから salt は戻せない。salt は 16 バイト以上）を 1〜2 行書く。
- 受け入れ条件:
  - [ ] `--mask-rules` ありの実行で、全 `--target` の全種類のファイルの先頭に、目印が入る。なしの実行では、出力が従来と 1 バイトも変わらない（単体テスト）
  - [ ] 同じデータ・ルール・salt で全ファイルがバイト一致する（`--jobs 1` と `2`、2 回の実行）。salt やルールが違えば目印が違う。salt の値が出力・ログに出ない
  - [ ] 前回の目印が違う・無いときに警告が 1 回出る。同じなら出ない。前回が無いと出ない（単体テスト）
  - [ ] 目印のあるファイルを MySQL（8.4）と、`--target sqlite` / `postgres` の出力で、復元できる（統合テスト）
  - [ ] README の「Masking rows」と出力の節を更新する

## B-182 [ready|P3] スキャン: 決定的なサンプリング（`--sample-percent`）
- 依存: B-177
- 概要: 本番と同じ量の表を全件読むと時間がかかるので、各表から決定的に一部の行だけを読めるようにする。サンプリングでは珍しい値を見逃す旨を README に書き、全件スキャンも選べる。
- 仕様:
  - 決定: フラグは `--sample-percent P`（`mysqldance scan` だけ。`P` は 0 より大きく 100 以下の整数。既定は付けない＝全件。100 は全件と同じ）。件数の指定（`--sample-rows`）は積まない。範囲外・整数でない値は使い方のエラー。
  - 決定: 行の選び方は、行の内容のハッシュ。サーバー側で `WHERE MOD(CRC32(<式>), 100) < P` とし、式は、キー（`TableInfo.OrderBy`）があればその列、なければ読む全列を `CONCAT_WS` でつなげたもの。同じデータなら同じ行が選ばれる。選んだ行の割合は `P`% に近いが、一致はしない（README に書く）。
  - 決定: `scan` の報告の `SCANNED` はサンプリングした行の数、`ROWS` もサンプリングの中の数。報告に、サンプリングしたことが分かる印を入れる（表: 先頭の 1 行 `sampled: P%`。JSON: 各行に `sample_percent`）。`P` を付けない実行の出力は 1 バイトも変わらない。`--check` と組み合わせたときは、サンプリングで見逃しうる旨の警告を `slog.Warn` で 1 回出す（失敗にはしない）。
  - 前提: 今の読み出しは `internal/scanrun/scanrun.go` の `scanTable` が `Reader.EachCells` を呼び、`source` の `SELECT`（`ORDER BY` なし）を使う。`EachCells` に条件を足す形にする（実装で決める）。`CRC32` は MySQL 5.5 / 5.6 / 5.7 / 8.x と MariaDB と TiDB にある。式に使う列は読み出す列に含まれていなくてもよい。BLOB など読まない列は式から除く（キーがなく読む列が無ければ、その表は全件読む）。
  - 前提: 設計書か README に、サーバー側の費用（全行を走査してハッシュを計算するので、転送は減るがサーバーの読み出しは減らない）を書く。
- 受け入れ条件:
  - [ ] `--sample-percent P` で、サンプリングした行だけが検査され、同じデータで同じ報告になる（2 回の実行で一致。単体テストと統合テスト）
  - [ ] `P` を付けない実行の出力は、従来と 1 バイトも変わらない。範囲外の `P` は使い方のエラー
  - [ ] 報告にサンプリングの印が出る。`--check` との組み合わせで警告が 1 回出る
  - [ ] README の「Scanning for sensitive values」の「How it reads」にあるサンプリングの記述を直し、見逃しとサーバーの費用を書く

## B-183 [ready|P3] スキャン: 検出結果からマスクのルールファイルの下書きを出す（`--suggest`）
- 依存: B-177, B-165
- 概要: 検出した列・JSON パスから、B-165 の形式のルールファイルの下書きを出力する。変換は検出したルールの種類から仮に選び、人が直して完成させる。
- 仕様:
  - 決定: フラグは `--suggest FILE`（`mysqldance scan` だけ）。下書きの YAML を `FILE` に書く。`FILE` が既にあればエラー（上書きしない）。報告は今までどおり標準出力に出る。`--suggest` は `--format` と独立。
  - 決定: ルールの ID から変換を選ぶ。`pii-email` と `pii-column-email` は `hash_email`、`pii-phone-jp` / `pii-phone-intl` / `pii-postal-jp` / `pii-credit-card` / `pii-my-number` / `pii-ipv4` / `pii-ipv6` と `pii-column-person-name` / `pii-column-phone` / `pii-column-address` / `pii-column-postal` / `pii-column-gov-id` / `pii-column-name-generic` は `hash_keep_shape`、`pii-column-freetext` は `scan_replace`（`builtin: [pii]`）。`pii-column-birth` と、そのほかの ID（利用者のルール、標準の gitleaks のルール）は、変換を選ばず、`# DB.TABLE.COLUMN: <ルール ID> was found; choose a transform` のコメントにする。
  - 決定: 1 つの列に複数のルールが当たったら、先に当たったルールの種類を選ぶ順は `scan_replace` > `hash_email` > `hash_keep_shape` とする（自由記述に電話番号が当たっても `scan_replace`）。JSON の列は、パスごとに `paths` の項目を作る（`hash_email` と `scan_replace` は JSON のパスの下で使えないので、`hash_keep_shape` にするか、コメントにする）。パスが `*`（100 超）や空のときは、列全体の判断を促すコメントにする。
  - 決定: 出した下書きを、`--mask-rules` と同じ検証（`internal/mask` の `Rules.Validate`、カタログとの照合）にかける。検証に通らない列（型に合わない変換、キーの列、外部キーの親子など）は、変換を書かず、`# DB.TABLE.COLUMN: <理由>` のコメントにする。`--mask-rules` も渡されているときは、すでに変換が当たっている列は出さない。検出の無い列は出さない。下書きの先頭に、下書きであることと、検出は目安であることのコメントを書く。
  - 前提: 検出の構造は `internal/scanrun/scanrun.go` の `Finding`（DB・表・列・パス・ルール・行数）。下書きは決定的（検出の並びのバイト順）。値や行の位置は書かない（報告と同じ）。ルールの書式は B-165（README の「Masking rows」）で、キーは `DB.TABLE.COLUMN`。
- 受け入れ条件:
  - [ ] `--suggest FILE` で、検出した列・パスの下書きが書かれ、変換が上の対応で選ばれる。既存のファイルがあればエラー（上書きしない）（単体テスト）
  - [ ] 検証に通らない列がコメントになり、書いた下書きの変換の行は `--mask-rules` として読める（下書きを `Rules.Validate` にかけて通る。統合テスト）
  - [ ] 同じデータで同じ下書きになる。値・行の位置が含まれない
  - [ ] README の「Scanning for sensitive values」にフラグと対応表、「下書きであって保証ではない」旨を書く

## B-186 [ready|P3] スキャン: テスト用でないホストの URL を検出する組み込みルール
- 依存: B-176
- 概要: 設定表に残った Webhook・S3・決済 API などの本番の URL を、テスト環境が叩かないよう検出する。許可するホスト（テスト用のもの）は利用者が設定で指定する。
- 仕様:
  - 決定: 組み込みのルール集 `urls`（ルール ID `url-non-test-host`）を足す。`pii-columns` と同じく、既定では有効にしない。`[extend] useBuiltin = ["urls"]` で有効にする（既存の `scan` の報告を、黙って増やさない）。
  - 決定: 検出するのは `http://` / `https://` / `ftp://` / `s3://` / `gs://` / `wss://` / `ws://` で始まる URL のホスト部。次のホストは、組み込みの許可リストで除く: `localhost`、`127.0.0.0/8` と `::1`、`*.localhost`、`*.test`、`*.example`、`*.invalid`、`*.local`、`example.com` / `example.net` / `example.org`（とその下のサブドメイン）。RFC 2606 / 6761 の予約名と、ループバックだけ。
  - 決定: 利用者が許可するホストは、gitleaks 互換の `[[rules.allowlists]]`（`regexes`、`regexTarget = "match"`）か、設定の `[allowlist]` で足す。専用のキーは足さない（B-176 の読み込みの範囲内）。
  - 前提: 組み込みのルール集は `internal/scan/builtin/*.toml`（`pii.toml`、`pii-columns.toml`）と、それを読む `internal/scan/builtin.go`。新しい `urls.toml` を足し、`useBuiltin` の名前の一覧と検証（`internal/scan/validate.go`）に `urls` を加える。許可リストは正規表現で書き、ホスト部だけに当たること（`https://example.com.evil.net/` のようなホストは許可されない）を単体テストで押さえる。
  - 前提: 検出は目安で、漏れがないことの保証にならない（README の「A finding is a hint」と同じ）。`scan_replace` の `builtin: [urls]` でも使えるかは、この項目では扱わない。
- 受け入れ条件:
  - [ ] `useBuiltin = ["urls"]` で、本番のホストの URL が検出され、組み込みの許可リストのホストは検出されない。許可リストに似せたホスト（`example.com.evil.net`）は検出される（単体テスト）
  - [ ] `useBuiltin` に書かない実行の報告は、従来と変わらない。利用者の許可リストで足したホストが除かれる
  - [ ] JSON 列でも文字列の葉ごとに検出される（既存の仕組み）
  - [ ] README の「Scanning for sensitive values」に、ルール集 `urls`、許可リスト、有効にする方法を書く

## B-189 [ready|P3] マスク: BLOB を同じバイト長の決定的なバイト列にする
- 依存: B-166
- 概要: BLOB・BINARY の中身を捨て、同じバイト長で、salt と元の値から決まるバイト列に置き換える。行サイズと I/O の量を保つ。
- 仕様:
  - 決定: 変換名は `hash_bytes`、引数なし。出力は、元の値と同じバイト長で、`HMAC-SHA256(key, 元の値のバイト列)` を種にして、カウンタ付きの `HMAC-SHA256`（ブロック番号を足す）をつないだバイト列。同じ値は、表・列・行が違っても同じ値になる（鍵は変換だけのもの。`DeriveKey(salt, "hash_bytes", 1)`）。NULL は NULL、長さ 0 は長さ 0。
  - 決定: 対象の型は `BINARY`、`VARBINARY`、`TINYBLOB` / `BLOB` / `MEDIUMBLOB` / `LONGBLOB`。`BIT`、`JSON`、文字列型、空間型は対象外（型の検査でエラー）。UUID の形を保つ変換は B-191 の範囲で、ここでは扱わない。
  - 決定: キーの列の制限と共通キー（`domain` / `when` / `on_null` / `on_collision`、JSON のパス）は `hash_keep_shape` と同じ（`BreaksKeys: true`、`NeedsSalt: true`）。`OrderBy` の列に使うと、バイナリの列は並びの検査で拒否される（設計書の既存の規則。`orderkey.go`）。
  - 前提: 登録は `internal/mask/fixed.go` の `DefaultRegistry`。値は `sqlvalue.Value` の BLOB の表現（16 進リテラルで出る）で受け、出力もその形に合わせる。大きい値（数 MB）でも、メモリは値 1 個分（2 コピー）に収める。計算量は `internal/maskbench` に足して測り、設計書 `docs/superpowers/specs/2026-11-18-mask-cost-measurement.md` に実測を書く。
  - 前提: `scan` は BLOB を読まない（README の「What is not scanned」）ので、`--check` の判定には影響しない。README の「What is not masked」に、BLOB のバイト長が残ることを書く。
- 受け入れ条件:
  - [ ] `hash_bytes` が登録され、バイナリ型だけに使える。それ以外の型、salt なしは、ダンプの前にエラー（単体テスト）
  - [ ] 同じ値は同じ値に、salt や `Version` が違えば別の値になる。バイト長は元と同じ。NULL と長さ 0 は変わらない。値がエラー・ログに出ない（単体テスト）
  - [ ] 全 `--target` と `--jobs 1` / `2` で全ファイルがバイト一致する。MySQL に復元して、バイナリの列の長さが元と同じで、変換した列だけが変わる（統合テスト）
  - [ ] `internal/maskbench` が測り、設計書に実測を書く。README の「Masking rows」を更新する

## B-190 [ready|P3] マスク: 文字列の並び順を保つ変換の方式を調べて設計書に書く
- 依存: B-167
- 概要: ハッシュ化で崩れる `ORDER BY`・範囲検索・`LIKE 'abc%'` の性能の違いを避けたい利用者向けに、並び順を保つ変換を選べるようにする。先頭 n 文字を残す案は情報が漏れるので、方式と README に書くトレードオフを、設計書で決める。コードは変えない。実装は、案を見てから別項目にする。
- 仕様:
  - 前提: 記録先は設計書（`docs/superpowers/specs/2026-11-09-mysqldance-design.md`）の末尾の新しい節。コードは変えない。使い捨ての実験は、リポジトリの外（スクラッチ）で、標準ライブラリの Go のプログラムで行う（依存を足さない）。
  - 前提: 比べる方式は少なくとも、(a) 先頭 n 文字を残して残りをハッシュにする、(b) 列の全値の辞書順の順位への写像（2 パス。値の集合を読む必要があり、`internal/extsort` を使えるか）、(c) 順序保存暗号（Boldyreva など。鍵から決定的。順序と分布の漏れが大きい）、(d) 並び順を保たない（今の `hash_keep_shape`）。評価の軸は、漏れる情報、決定性（同じデータ・鍵でバイト一致、差分の局所性：1 行の変更が他の行を変えないか）、メモリと時間、照合順序（`_ci`、`utf8mb4_0900_ai_ci` など）との関係、UNIQUE / 外部キー / 主キーに使えるか、`INSERT` の区切りと「キーの列の並びは変換後の値の順」（B-171）との関係。
  - 前提: 差分の局所性を満たさない方式（(b) は他の行の追加で全行が変わる）は、その理由を書く。決定性を満たせない方式は、不採用と書く。
- 受け入れ条件:
  - [ ] 4 つの方式を、上の軸で比べ、実験で確かめた事実（決定性、1 行を足したときの出力の変化、メモリ）を設計書に記録する
  - [ ] 実装するなら採る方式と、README に書くトレードオフ（漏れる情報）、実装を分ける案（別項目）を設計書に書く。採る方式が無ければ、その理由を書いて、B-190 の結論にする

## B-191 [todo|P3] マスク: UUID・ULID の形式を保つ変換
- 依存: B-167
- 概要: UUID のバージョンビットや ULID の時刻部分など、形式の意味を保ったまま置き換える。BINARY(16) の列にも使える。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-192 [todo|P3] マスク: ルールの結果を数行だけ端末に出して確かめる（プレビュー）
- 依存: B-166
- 概要: 指定した表から数行を読み、「変換前 → 変換後」を端末にだけ表示する。ファイルには書かない。実行した本人が機密を目にすることを、README に明記する。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-193 [todo|P3] スキャン: マスク後のダンプファイルを入力にして検査する
- 依存: B-177
- 概要: `scan` が DB だけでなく、`mysqldance` が出力した `.sql` ファイルも読めるようにする。マスクしたはずの出力に機密が残っていないかを、渡す前に CI で確かめられる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-194 [todo|P3] マスク: 列の `COMMENT` のタグからルールを読む
- 依存: B-165
- 概要: 列の `COMMENT` に `@mask:email` のようなタグを書くと、ルールファイルなしでも変換が決まる。ルールファイルとの優先関係は仕様で決める。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-195 [todo|P3] 表ごとの行の絞り込み（`--where DB.TABLE=条件`）
- 概要: 社内アカウントを除く、ログ表は直近 N 件だけ、などの用途で、表ごとに出力する行を絞る。`--exclude-table` の行版。行数が変わるので、README に明記する。条件の書き方と検証は仕様で決める。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-197 [todo|P3] k の測定: ダンプファイルを入力にして、マスク後の k を測る
- 依存: B-193, B-196
- 概要: B-196 の測定を、マスク後のダンプファイルにも行えるようにする。外部に渡す前の最終確認として、渡すファイルそのものを測れる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-198 [todo|P3] マスク: 一般化の変換（日付の切り捨て、数値のバケット化、先頭だけ残す）
- 依存: B-166
- 概要: 生年月日 → 年月、年齢 → 10 歳刻み、郵便番号 → 上 3 桁のように、値の粒度を落とす。k の改善に使う。値の種類が減ってインデックスの選択性が変わる旨を README に書く。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-199 [todo|P3] マスク: 1 つの salt から環境ごとの鍵を導く（`--mask-context`）
- 依存: B-167
- 概要: `--mask-context staging-a` のように名前を渡すと、`HMAC(salt, context)` から導いた鍵で変換する。秘密の salt は 1 つだけ管理しながら、環境どうしで値が一致しないようにできる。列ごとの鍵は、変換名・バージョン・`domain`（なければ `DB.TABLE.COLUMN`）から導く。`domain` を付けない限り別の列は別の値になることを README に書く。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-200 [todo|P3] `mask-value` サブコマンド: ルールと値を渡して、変換後の値を出す
- 依存: B-167
- 概要: テスト環境で見つかった不具合の再現のために、salt を持つ人が、本番の候補の値を同じ方法で変換して、元の行を突き止められるようにする。B-192（プレビュー）と近い。値が端末に出ることを README に明記する。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-205 [todo|P3] マスク: MariaDB の JSON 列（`LONGTEXT`）にも `paths` のルールを使えるようにする
- 依存: B-169
- 概要: MariaDB は JSON を `LONGTEXT` として持ち、ドライバとカタログも `LONGTEXT` と報告する。B-165 の検証は型名が `JSON` の列にだけ `paths` を許すので、MariaDB の JSON 列には JSON のパスごとのルールを書けない。カタログから JSON の列を見分ける方法（`JSON_VALID` の CHECK 制約など）と、`task test:integration:mariadb` での確認を、仕様で決める。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-207 [todo|P3] トリガー・ルーチン・イベントの `DELIMITER` で始まる行の検査を、引用符とコメントの外の桁 0 の行だけに狭める
- 依存: B-103
- 概要: B-103 の実機の確認（設計書 11 節）で、既定の `mysql` / `mariadb` クライアントは本体の `DELIMITER` の行をコマンドとして実行せず、文字列・コメントの中の行と字下げした行は、そのまま復元できると分かった。危ないのは、引用符とコメントの外の、桁 0 が `delimiter` で始まる行だけ（クライアントが改行を落とす）。今の `hasDelimiterLine` はこれらを全部拒否するので、狭める。本体は変えず、残る場合はエラーのままにする。字句解析は B-162 と共有できるかを見る。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-208 [todo|P3] マスク: `fixed` / `nullify` の値が CHECK 制約とパーティションの境界に合うかを、ダンプの前に検査する
- 依存: B-166
- 概要: B-166 の `fixed` は、型・長さ・文字集合・キーの検査はするが、CHECK 制約（`Defs` が名前だけ読む）とパーティション式は見ない。`CHECK (status <> '')` の列に `fixed: ""` を置く、`PARTITION BY RANGE` のどの範囲にも入らない値を置く、などはダンプが通り、復元の `INSERT` で失敗する。CHECK の式は読んでいないので、検査するか、そうした列への変換を拒否するか、警告するかを仕様で決める。それまで README には「検査しない」と書く。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-209 [todo|P3] 統合テストの、`origin/main` で既に落ちるテストを直す（MariaDB、MySQL 5.7、MySQL 5.6）
- 概要: B-166 の確認で、次のテストが `origin/main` でも失敗した。`task test:integration:mariadb`: `TestSQLiteFloatDoubleRoundTrip`（`-0` の警告がログに出ない）。`task test:integration:mysql57`: `TestSQLiteRoundTrip`（`ISNULL()` のビューが SQLite に変換できず、期待する警告と一致しない）、`TestPostgresForeignKeysBetweenDatabases`（他の実行が PostgreSQL に残した DB の外部キーが一覧に混ざる）。`task test:integration:mysql56`: `TestPostgresViews`、`TestPostgresLongColumnNames`。原因がテストの前提か実装かを調べ、直すか、サーバーごとに skip する理由を書く。`README.md` の Compatibility の「Tested」の根拠にも関わる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-210 [todo|P3] スキャン: 組み込みの PII ルールの境界が、隣り合う値と続く数字で取りこぼす場合を直す
- 依存: B-180
- 概要: B-180 の組み込みルールは、先読みの無い RE2 で、前後の境界を一致に含める。そのため (1) 1 文字の区切りで隣り合う同じルールの値（`03-1234-5678/03-1234-5679`）の後の方を落とす、(2) カード番号の後に空白と数字が続く（`4111111111111111 123`）と、長く取った全体が Luhn に通らず有効な番号を落とす。次のどれかを仕様で決める: 一致の探索を、秘密の値の終わりから再開する（`Config.Scan` を変える。標準の gitleaks ルールの検出が増えないかを確かめる）、`validate` が失敗したときに短い候補を試す、正規表現側で境界を持たない形にする。設計書 20.5 の取りこぼしの節を更新する。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-211 [todo|P3] ロールを持つアカウントで、見えないトリガー・ルーチン・イベントを黙って落とさない
- 依存: B-110
- 概要: B-110 の権限の確認は、`SHOW GRANTS` に `GRANT role TO account` の行があると、権限が分からないので検査を飛ばして警告だけを出す（MySQL 8.4 で、ロールの権限は、ロールが有効なら `SHOW GRANTS` に畳み込まれ、有効でなければ見えない物は見えないまま。設計書 11 節）。ロールが有効でない（`activate_all_roles_on_login` が OFF で既定のロールもない）アカウントは、トリガーなどが列挙されないのに、警告つきで出力から外れ、前回のファイルも古いファイルとして消える。ロールの行があるときの検査（有効なロールの権限を読む、`SHOW GRANTS ... USING` を使う、など）を仕様で決める。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-212 [todo|P3] MariaDB で `TestSQLiteFloatDoubleRoundTrip` が失敗する
- 概要: `task test:integration:mariadb` で、`internal/dump` の `TestSQLiteFloatDoubleRoundTrip` が「column `f` holds 1 value of -0, which SQLite stores as 0」の警告をログに見つけられず失敗する。`origin/main`（B-112 の commit）でも同じ。B-113 の統合テストで見つけた。
- 受け入れ条件:
  - [ ] 原因を調べ、テストまたは実装を直して、`task test:integration:mariadb` でこのテストが通る

## B-213 [todo|P3] MySQL 5.7 で `TestPostgresForeignKeysBetweenDatabases` と `TestSQLiteRoundTrip` が失敗する
- 概要: `task test:integration:mysql57` で `internal/dump` の 2 件が失敗する。`TestPostgresForeignKeysBetweenDatabases` は、期待した外部キー 2 件のほかに、別のテストの DB の外部キー（`child` → `d`）が混ざる。`TestSQLiteRoundTrip` は、5.7 が `isnull()` で書くビューが変換されず、期待した警告と `v` が出ない。`origin/main`（B-112 の commit）でも同じ。B-113 の統合テストで見つけた。
- 受け入れ条件:
  - [ ] 原因を調べ、テストまたは実装を直して、`task test:integration:mysql57` でこの 2 件が通る

## B-214 [todo|P3] MySQL 5.6 で生成列を使うテスト 3 件が失敗する
- 概要: `task test:integration:mysql56` で、`internal/dump` の `TestStrictColumns`・`TestPostgresViews`・`TestPostgresLongColumnNames` が、生成列を含む `CREATE TABLE`（MySQL 5.6 に無い構文）の構文エラーで失敗する。`origin/main`（B-112 の commit）でも同じ。`TestDefs` のように、5.6 では生成列を使わないか、テストを skip する。B-113 の統合テストで見つけた。
- 受け入れ条件:
  - [ ] 3 件を 5.6 で通す（生成列を外すか skip する）。`task test:integration:mysql56` で `internal/dump` が通る

## B-215 [todo|P3] SQLite 向けの出力で、親の生成列を参照する外部キーを警告して落とす
- 概要: B-114 のレビューで指摘された（B-114 以前からの挙動）。`isSQLiteParentKey` は親の索引だけを見るので、親の生成列（SQLite の親には無い列）を参照する外部キーを出力してしまい、外部キーを有効にすると子への書き込みが失敗する。PostgreSQL のライタは `references a generated column` で落とす。SQLite もこれに揃える。
- 受け入れ条件:
  - [ ] 親の生成列を参照する外部キーは、出力せず、理由つきの警告になる（単体テスト）
  - [ ] 親が生成列を参照しない外部キーの出力は変わらない
  - [ ] README の SQLite の節を更新する

## B-216 [todo|P3] `--exclude-table` の外部キーの警告を、外部キーを落とす `--target` と食い違わないようにする
- 依存: B-114
- 概要: B-114 のレビューで指摘された。`--exclude-table` の警告 `foreign key ... references table ..., which is excluded; the output still refers to it` は、B-114 以降の `--target sqlite`（と、外部キーを落とす `--target postgres`）では偽になる（外部キーは出力されない）。README の「Excluding tables」は「文面は MySQL 向け」と書くだけ。`--target` ごとに文面を変えるか、警告をライタ側に任せるか、方針を決める。
- 受け入れ条件:
  - [ ] `--target sqlite` で外した表を親にする外部キーに、食い違う 2 つの警告が出ない
  - [ ] `--target mysql` の警告は変わらない
  - [ ] README の「Excluding tables」を合わせる

## B-217 [todo|P3] PostgreSQL 向けのビュー: `ORDER BY` の中の、`GROUP BY` に入っていない列と、`HAVING` の中の別名を検査する
- 依存: B-115
- 概要: `sql_mode` から `ONLY_FULL_GROUP_BY` を外して作った MySQL のビューには、`ORDER BY` の中に `GROUP BY` に入っていない列を持つものがある。MySQL は `HAVING` の中の `GROUP BY` に入っていない列を `SELECT` 句の列だけに限る（今の検査がすでに拒否する）が、`HAVING` の中の別名は別名のまま出力する。PostgreSQL はどちらも `CREATE VIEW` で拒否するので、B-064 の検査（`internal/writer/postgresview.go`）で理由つきの警告にして出力しない。B-115 の方針（設計書 21 節。形は o1 と h7、主キーの免除は `SELECT` 句と同じ）に従う。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-218 [todo|P3] PostgreSQL 向けのビュー: boolean 列と整数列の混在（`CASE` の枝、`UNION` の枝、列同士の比較、別のビューを通した boolean 列）を検査する
- 依存: B-115, B-220
- 概要: `CASE` の枝・`UNION` の枝・列同士の比較で boolean 列と整数列が混ざる形と、別のビューを通して読む boolean 列（`v.col = 1`、算術、`SUM`、条件に使うときの `(0 <> v.col)`）は、PostgreSQL が拒否するが、B-064 の検査はまだ見ていない。B-115 の方針（設計書 21 節。型を推論せず、列を解決できて相手が数と分かる形だけを拒否し、相手の型が分からなければ出力して注意の警告を出す）に従う。B-220 の部品（`FROM` の別名とテーブルの対応）を使う。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-219 [todo|P3] PostgreSQL 向けのビュー: `GROUP BY` の依存の判定（別名つきテーブルの主キー、`GROUP BY` の列だけでできた式）を直す
- 依存: B-115, B-220
- 概要: 今は、別名つきテーブルの主キーによる `GROUP BY` の依存を判定せず（主キーの免除をしない）、`GROUP BY` の列だけでできた式（`UPPER(t.a)` など）の `SELECT` を拒否する。PostgreSQL が受け付ける形を出力できるようにする。B-115 の方針（設計書 21 節。形は a1 / a2 / a10 と e1 / e2 / e4 / e6 / e8）に従う。B-220 の部品（`FROM` の別名とテーブルの対応）を使う。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-220 [todo|P3] PostgreSQL 向けのビュー: 列名だけで判定している boolean 列・生成列が、別テーブルの同名の列で過剰に拒否される問題を直す
- 依存: B-115
- 概要: boolean 列と生成列を列名だけで判定しているため、別のテーブルの同名の列があると、PostgreSQL が受け付けるビューも拒否される。どのテーブルの列かを解決してから判定する。B-115 の方針（設計書 21 節。形は n1 / n2 / n3 / n5 / n6）に従う。共通の部品（`FROM` の別名とテーブルの対応。`internal/writer/postgresview_scope.go`）をここで作り、B-218・B-219 が使う。列を解決できないとき（派生テーブルなど）は、今のとおり名前だけで拒否する。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-221 [todo|P3] マスク: JSON のパスの変換が、その JSON の式を含む UNIQUE インデックスで衝突するかを検出する
- 依存: B-169
- 概要: JSON 列のパスに `hash_keep_shape` を掛けても、その列の式を含む UNIQUE インデックス（関数インデックス、生成列のインデックス）は衝突の検査（B-168）に入らず、復元で初めて重複が分かる。B-169 のコードレビューで出た範囲外の指摘。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-222 [todo|P3] マスク: 外部キーの親子の列の照合順序が大文字小文字・末尾空白を区別しないとき、`domain` で同じ値にしても参照が切れる問題の扱いを決める
- 依存: B-170
- 概要: `hash_keep_shape` は値のバイト列をハッシュするが、サーバーは外部キーを列の照合順序で照合する。`_ci` や `PAD SPACE` の列では、親の `ABC` に子の `abc` が対応しうるが、変換後は別の値になり参照が切れる。検査で拒否する、ハッシュの入力を照合順序で正規化する、README の制約のままにする、のどれにするかを決める。B-170 のコードレビューで出た範囲外の指摘（B-170 は README に制約として書いた）。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-227 [todo|P3] 調査: 毎回の `git gc --aggressive` の時間とメモリを、大きい出力と多い世代で測る
- 依存: B-223
- 概要: `--git-commit` は記録のたびに `git gc --aggressive --prune=now` を実行し、全 delta を計算し直す。測定は 17 MiB × 14 世代だけなので、数百 MB の出力や数十世代で時間とメモリがどう増えるかを測り、結果を設計書に書く。`pack.windowMemory` の上限、通常の `gc --prune=now`、`--aggressive` を週 1 回にする、のどれにするかは、結果を見てから別の項目にする。コードは変えない。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-228 [todo|P3] 調査: 古い git（2.7 から 2.47 未満）で `internal/gitgen` が動くかを実機で確かめる
- 依存: B-223
- 概要: B-223 の README は、git 2.47.3 だけで確かめ、`git remote get-url`（2.7）などから最低バージョンを 2.7 と見込んでいる。Docker で古い git（2.7 に近いもの、2.20、2.25 など）を入れ、`internal/gitgen` と `internal/dump` の git のテストを流して、動く最低のバージョンを確かめる。結果で README の「Requirements」を直す。落ちるところが見つかったら、直す項目は別に積む。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-229 [todo|P3] git 世代: 使う `git` をフルパスで指定する（`--git-path=/opt/custom/bin/git-2.54.0`）
- 依存: B-223
- 概要: 今は PATH の先頭の `git` が使われ、指定する方法もログに出す方法もない。`--git-path` で `git` の実行ファイルをフルパスで指定できるようにし、事前検査・記録・push のすべてがそれを使う。どの `git` を使ったか（パスとバージョン）をログに出すかも、仕様で決める。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-230 [todo|P3] 調査: betterleaks の既定設定（`config/betterleaks.toml`）に対応できるかを調べる
- 依存: B-176
- 差し戻し（impl-backlog、2026-11-29）: 仕様の前提が、取得する版と合わない。GitHub の最新のリリース（プレリリースを除く）は `v1.10.1` だが、その版には `scan` パッケージも `analyze` / `revoke` / `valueGroup` も無い。仕様の数字と `scan.Scanner` の記述は、`v2.0.0-rc.16`（プレリリース）と `main` のもの。決定（2026-11-29）: `v2` の正式版（`v2.0.0`）が出るまで着手しない。優先度は P2 から P3 に下げた。正式版が出たら、そのタグで仕様の数字・パッケージ名・設計書の節番号（20.7 は B-204 が使用済みなので 20.8）を確かめ直し、`refine-backlog` で仕様を直してから `ready` にする。
  - `v1.10.1`: モジュールは `github.com/betterleaks/betterleaks`（`/v2` なし）、`detect` パッケージ（`scan` なし）。`config/betterleaks.toml` は 571,393 バイト、SHA-256 `3489c504...64fa`、466 ルール（`filter` 419、`validate` 229、`components` 37、`path` 5、`skipReport` 44、`secretGroup` 3、`specificity` 5。`analyze` / `revoke` / `valueGroup` は無く、最上位に `filter` と `prefilter` がある）。
  - `v2.0.0-rc.16`（2026-11-27）と `main`: モジュールは `github.com/betterleaks/betterleaks/v2`、486 ルール（`filter` 441 + 最上位の 1 = 442、`validate` 258、`analyze` 79、`revoke` 13、`components` 39、`valueGroup` 3、`prefilter` は最上位の 1）。仕様の数字と一致する。
  - 退けた案: プレリリースのタグを固定する案、`v1.10.1` で調べて `detect` に読み替える案。
- 概要: B-204 は gitleaks の標準ルール集だけを取り込む。betterleaks の既定設定は、Expr（`expr-lang/expr`）式の `filter` / `prefilter`（486 ルール中 442 が `filter` を持つ）と、秘密を使って外部へ HTTP 要求を送りうる `validate` / `analyze` / `revoke` を持つ。B-176 は未対応のキーをエラーにする方針（設計書 20.1）なので、そのままは読めない。Expr を評価するか、`filter` の意味を既存の許可リストへ写すか、betterleaks を Go のライブラリとして使うか、取り込む範囲を決め、設計書 20 節に書く。コードは変えない。
- 仕様:
  - 前提: 調べる対象は betterleaks のリポジトリの `config/betterleaks.toml`。調査の時点の最新のリリースのタグ（今は `v1.10.1`）で取得して、タグと SHA-256 を設計書に記録する。`main` は動くので使わない。
  - 前提: 調べる中身は、今わかっていること（486 ルール、`filter` 442、`validate` 258、`analyze` 79、`revoke` 13、`components` 39、`valueGroup` 3、`prefilter` 1）の裏づけと、`filter` / `prefilter` の式で使う関数と変数（`matchesAny`、`attributes["path"]` など）の一覧。`DB.TABLE.COLUMN` の `path` に当たる式が、DB では何を意味するか（B-206 のファイル向けの `paths` と同じ問題）も書く。
  - 前提: `validate` / `analyze` / `revoke` は、秘密を外部へ送るので、本ツールは評価しない。B-204 の方針（取り込むときに捨てる）と同じく、読んで捨てる案で検出が弱くならないか（`validate` は検出の後の判定で、検出そのものを変えない）を、式の構造から確かめて書く。`components`（複数のルールの組）は検出を変えるかを確かめる。
  - 前提: 外部通信について、betterleaks の文書とソース（`scan/doc.go`、`docs/config.md`）には、`scan.Scanner` はプロバイダーへの要求を送らず、`validate` / `analyze` は別の `analyze.Analyzer` が実行し、`revoke` は `revoke` コマンドだけが実行する、とある。これを、実際に `scan` と `config` だけを import した小さなプログラムで、通信しないこと（接続を拒否する環境で動くこと）まで確かめて記録する（プログラムはリポジトリに入れない）。
  - 前提: 比べる案は 3 つ。(a) Expr の評価器（`github.com/expr-lang/expr`）を依存に足し、`filter` を自前で評価する、(b) `filter` の式の種類を調べ、既存の許可リスト（`regexes`、`stopwords`、`paths`）に写せるものだけ写し、写せないものは取り込まずに一覧にする、(c) betterleaks（`github.com/betterleaks/betterleaks/v2` の `config` と `scan`）を依存に足し、設定の読み込みと検出を任せる。比べる観点は、依存の大きさとバイナリの大きさ（実測）、Go の版の要求（今は `go 1.26.0`）と本リポジトリの `go.mod` との整合、決定性（式が時刻や外部の状態を使わないか）、取りこぼしの範囲、`internal/scan` が守る性質（値・一部・位置を出さない、許可リストの `paths` を `DB.TABLE.COLUMN` に当てる、検出の並びが決定的）を保てるか。推奨を 1 つ書く。
  - 前提: コードは変えない。結果は設計書 20 節の新しい小節（20.7）に書く。実装の項目は、この結果を見てから別に積む。
- 受け入れ条件:
  - [ ] 既定設定（版を固定して取得）の `filter` / `prefilter` / `components` / `confidence` / `valueGroup` / `specificity` の意味を、`filter` の式の種類ごとの件数とあわせて記録する
  - [ ] `validate` / `analyze` / `revoke` は秘密を外部へ送るので、評価せず、読んだうえで捨てる（または拒否する）扱いの案と、検出が弱くならない根拠を書く
  - [ ] Expr を自前で評価する案、式を許可リストへ写す案、betterleaks をライブラリとして使う案を、依存とバイナリの大きさ（実測）、決定性、取りこぼし、`internal/scan` の性質を保てるかの面で比べて、推奨を書く。ライブラリとして使うときに通信しないことを実機で確かめる
  - [ ] MIT のライセンス表示、ファイルの大きさ（約 680KB）、取得と版の固定の案を書く
  - [ ] 結果を設計書 20 節に書き、実装の項目（B-204 の枠組みの再利用を前提）の分け方を示す

## B-231 [todo|P3] マスク: `derive` を主キー・並び順のキーの列に使えるようにする
- 依存: B-187
- 概要: B-187 の `derive` は、受け入れ条件どおり主キー・並び順のキーの列を拒否している。B-171 は行を変換してから新しいキーで並べ替えるので、導出の値は並べ替えの前に決まり、技術的には許せる可能性が高い。拒否をやめ、キーの列で `derive` が使えるようにする。
- 受け入れ条件:
  - [ ] 主キー・並び順のキーの列に `derive` を書いたとき、行が導出後の値のキーで並び、`--jobs` を問わず同じ出力になる（`checkSortable` を通す）
  - [ ] 導出元の列が同じキーの別の列のときの扱い（導出の値が並べ替えの前に決まること）がテストで確かめられている
  - [ ] 主キー・並び順のキーの導出の列の衝突が、B-168 の検査で検出される
  - [ ] README の `derive` の節と「Columns of keys」を更新する

## B-232 [todo|P3] マスク: `scan_replace` の `config` を、同じファイルなら列ごとに読み直さず 1 回だけ読む
- 依存: B-188
- 概要: B-188 の `scan_replace` は、規則 1 つ（列 1 つ）ごとに `scan.Load` / `scan.WithBuiltin` で設定を読み、正規表現をコンパイルする。同じ `config`（または同じ `builtin`）を多数の列に書くと、`Resolve` で同じ読み込みとコンパイルを列の数だけ繰り返す。`Resolve` の間だけ、解決後のパスまたは `builtin` の並びで、読んだ `*scan.Config`（読み取り専用）を使い回す。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。読み込みの回数を測り、効果があるかを先に確かめる

## B-236 [todo|P3] `mysqldance check` に、文字集合に割り当てのない符号の検出（C17）を足す
- 依存: B-248
- 概要: B-118 の救済の 4 つ目。設計書 11 節の往復の比較で、割り当てのない符号を持つ列を、表・列ごとの件数で挙げる（1 回の走査で列ごとの `SUM`。4,000,000 行 × 3 列で約 3.5 秒）。ダンプが自動で救済すること（B-234）と、`--target sqlite` / `postgres` で止まる表（B-235）を併せて知らせる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。重大度、報告の文言、設計書 13.4 の表への C17 の追加を決める
  - [ ] 割り当てのない符号を持つ列が、表・列・件数で報告され、持たない DB では何も出ない（`task test:integration`）

## B-237 [todo|P3] git 世代: git を呼ぶときに、別のリポジトリや設定へ向ける環境変数を取り除く
- 依存: B-226
- 概要: `internal/gitgen` は `GIT_DIR` / `GIT_INDEX_FILE` / `GIT_WORK_TREE` だけを取り除いて git を呼ぶ。hook やラッパーから呼ばれたとき、`GIT_COMMON_DIR` / `GIT_OBJECT_DIRECTORY` / `GIT_NAMESPACE` / `GIT_CONFIG_COUNT` / `GIT_CONFIG_PARAMETERS` などが残り、別のリポジトリや設定を見たり root のハッシュが変わったりしうる。B-226 のコードレビューで出た範囲外の指摘。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。取り除く変数の一覧（`git rev-parse --local-env-vars` を使うか）を決める

## B-238 [todo|P3] 割り当てのない符号の判定で増える読み出しの時間を減らす
- 依存: B-233
- 概要: B-233 の判定の式で、`cp932` の 4,000,000 行（3 列）のダンプが +31%（5.82 秒 → 7.60 秒）になり、基準の 25% を超えた。ASCII だけの値を飛ばす案は、正しい判定にすると速くならなかった（設計書 11 節）。増え分はほぼサーバーの変換の CPU。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。対象の列を利用者が外す指定、判定の式の別の書き方（`CONVERT` を 1 回にするなど）、許す増え分を決める

## B-239 [todo|P3] MariaDB 10.11 の統合テスト 3 件が origin/main で失敗する原因を調べる
- 概要: `task test:integration:mariadb` で、`TestMaskDumpJSONPaths`（`->>` が構文エラー）、`TestSQLiteFloatDoubleRoundTrip`（`-0` のログが出ない）、`TestExecuteMarksWhatTheRulesCoverOnAServer`（JSON 列が TEXT）が失敗する。B-233 の変更前の `origin/main` でも同じに失敗する（2026-11-30、`mariadb:10.11`）。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。MariaDB で skip させるのか、直すのか、README の「Compatibility」への影響を決める

## B-240 [todo|P3] MySQL 5.7.44 と 5.6.51 の統合テストの失敗を調べる
- 概要: `task test:integration:mysql57` で、`TestSQLiteRoundTrip`（5.7 のビューの定義に `ISNULL()` があり、`--target sqlite` でビュー `v` が出力されない）が失敗する。B-233 の変更前の `origin/main` でも同じ（2026-11-30、`mysql:5.7.44`）。`TestPostgresForeignKeysBetweenDatabases` も同じ実行で失敗したが、単独では通る。PostgreSQL のコンテナに、ほかのテストのデータベースが残っているときに外部キーの一覧が増えるためとみている（未確認）。5.6.51 では、`internal/dump` の `TestMaskDumpJSONPaths`、`TestStrictColumns`、`TestPostgresViews`、`TestPostgresLongColumnNames` と、`internal/scanrun` の `TestExecuteOnAServer`、`TestExecuteMarksWhatTheRulesCoverOnAServer` が、5.6 にない `JSON` 型や生成列を作ろうとして構文エラーになる（B-233 はこれらのテストを変えていない。`skipOnMySQL56` を付けるかどうかは未確認）。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。5.7 で skip させるのか、直すのか、PostgreSQL のテストを自分のデータベースだけで比べるように直すのかを決める

## B-241 [todo|P3] `mysqldance check` が読み取りだけであることを、サーバーの `Com_*` カウンタで確かめる
- 依存: B-122
- 概要: 設計書 13.6 の 4。B-122 は、送った文を記録して許可リストと照らすところまで（13.6 の 1 と 3）を入れた。検査の終わりに同じセッションの `SHOW SESSION STATUS LIKE 'Com_%'` を読み、`Com_flush`、`Com_lock_tables`、`Com_insert`、`Com_update`、`Com_delete`、`Com_create_*`、`Com_drop_*`、`Com_alter_*`、`Com_grant` などが 0 であることを、統合テストで確かめる。記録のラッパーが見落とした文を、サーバーの数え方で捕まえる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。`Inspect` が最後に読むのか、テスト用の接続の差し込み口で読むのか（本番の `check` は `SHOW SESSION STATUS` を足さない方がよいか）、数える `Com_*` の一覧、版ごとの違い（5.6 と MariaDB）を決める
  - [ ] 統合テストが、`check` の検査の終わりに `Com_*` の書き込み・ロック・DDL の系統が 0 であることを確かめる（`task test:integration`）

## B-242 [todo|P3] `VECTOR` 型の列の値を、`--target mysql` で 16 進リテラルで出す
- 依存: B-135
- 概要: B-135 の結果（設計書 11 節）。MySQL 9.7.4 の `VECTOR` 列は、値がバイナリの文字列リテラルとして出て、復元が `ERROR 6136` で失敗する。16 進リテラル `0x...` なら元の値と一致した。`vector` の列を 16 進で出す。`--target sqlite` / `postgres` は、今のエラーのまま。同じ変更で、README の互換性の表の 9.7.4 の行（`Conditional`: `VECTOR` の列を除く）と、`mysqldance check` の `C01`（9.x は `info`）を更新する。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。`vector` の判定（`DATA_TYPE`）、9.x の版ごとの扱い、`C01` の変え方、統合テストを `task` に足すか（9.x のイメージを使う）を決める

## B-243 [todo|P3] `--target mysql` のデータファイルを `START TRANSACTION;` と `COMMIT;` で包む
- 依存: B-136
- 概要: B-136 の結果（設計書 22 節）。MySQL 8.4.13 で、100 万行の復元が 8.10 s から 2.92 s になった（中央値、各 3 回）。失敗時は、InnoDB の表では何も残らない。MySQL 向けのデータファイルの、ヘッダの `USE` のあとに `START TRANSACTION;`、最後の `INSERT` のあとに `COMMIT;` を足す。SQLite・PostgreSQL 向けは今のまま。実装後の最初のダンプは、全データファイルに 2 行の差分が出る。同じ変更で、README の出力形式の節を更新する。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。空の表のデータファイルの有無、`--jobs` や複数ファイルに分かれる表での位置、大きい表（100 万行より大きい）で undo log が問題にならないかの確認、MySQL 5.6 / 5.7 / MariaDB での確認、`Taskfile.yml` の統合テストの足し方を決める

## B-245 [todo|P3] `mysqldance check` に、カタログで分かる検査（C04 から C07）を足す
- 依存: B-122
- 概要: B-123 の分割の 1 つ目。設計書 13.9 の 3 のうち、判定を結果の列を返す関数に分けてある C04（`viewDefinitionFindings`）、C05（`columnVisibilityFindings`）、C06（`nonInnoDBFindings`）、C07（`tableTypeFindings`）を、`source.Inspect` から呼ぶ。`Inspect` は今 `Snapshot` を持たないので、カタログを読む部分を、ロックもスナップショットも取らない読み取りだけの形で足す。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。`Inspect` がカタログを読む形（`Snapshot` の読み出しを使い回すか、読み取り専用の別の読み出しを足すか）と、`--no-lock` による C06 の重大度の違い（`--no-lock` は B-246 で足すので、ここでは常にロックありの場合）を決める

## B-246 [todo|P3] `mysqldance check` に、ロック権限の検査（C03）と `--jobs` / `--no-lock` を足す
- 依存: B-245
- 概要: B-123 の分割の 2 つ目。設計書 13.4 の C03。`SHOW GRANTS FOR CURRENT_USER()`（`internal/source/grants.go` の `parseGrants`）から `RELOAD` / `FLUSH_TABLES` / `ALL PRIVILEGES` を探し、`--jobs` と `--no-lock`（ダンプで使う予定のオプション。13.3）に応じた重大度で報告する。`--no-lock` のときの C06 の重大度（warn）もここで足す。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。`Snapshot` の `readGrants` を `Inspect` から使えるか、権限が判定できないときの `unknown` の文言、`--jobs` / `--no-lock` の検証（ダンプと同じ規則）を決める

## B-247 [todo|P3] `mysqldance check` に、変数と一覧の検査（C08、C10、C13、C16）を足す
- 依存: B-245
- 概要: B-123 の分割の 3 つ目。設計書 13.4 の C08（`show_create_table_verbosity`。変数のない版では出さない）、C10（`lower_case_table_names`）、C13（キーのない大きい表）、C16（文字セットと照合順序の一覧）。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。C10 の「大文字小文字だけ違う表」の判定をダンプの判定と共有する形、C16 の出力の並び、README の `check` の節に項目の一覧を書く範囲を決める

## B-248 [todo|P3] `mysqldance check` に、ゼロ日付の検査（C09）と `--no-scan` を足す
- 依存: B-122
- 概要: B-124 の分割の 1 つ目。設計書 13.4 の C09（`explicit_defaults_for_timestamp`、`sql_mode`、`COLUMN_DEFAULT` の `0000-00-00`、行の値の検査）と、行を読む検査を省く `--no-scan`、`--target`（重大度が `--target` で変わるため）を足す。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。行を読む問い合わせの形（`READ ONLY` のトランザクションの一貫した読み取り。13.6）、`--target` の受け取り方、`--no-scan` で省いた項目の出力への出し方を決める

## B-249 [todo|P3] `mysqldance check` に、`--target` に入らない値の検査（C11）を足す
- 依存: B-248
- 概要: B-124 の分割の 2 つ目。設計書 13.4 の C11。行をダンプと同じライタの変換に通して（13.7）、`--target postgres` で止まる値を表・列ごとの件数で報告する。`--target sqlite` の構造の警告もここで足す。同じ DB を `--target postgres` でダンプしたときの成否と一致することをテストで確かめる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。ライタの変換だけを呼ぶ口（出力は捨てる）をどこに置くか、`sqlite` の構造の警告の取り出し方、C09 との重複の扱いを決める

## B-251 [todo|P3] `--target postgres` の接頭辞インデックスを、復元が止まらない形で出力する
- 概要: B-142 の案（設計書 11 節）の実装。接頭辞インデックスを列全体の btree にすると、値が大きいときに復元が止まる。非 UNIQUE は `USING hash`、UNIQUE は式の `CREATE UNIQUE INDEX`（`left(col, n)`、バイナリ型は `substring`）にし、`n` × 最大バイト幅が 2,692 を超える UNIQUE は警告して落とす。SQLite 向けと主キーの接頭辞は変えない。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。警告の文言、最大バイト幅の取り方、複数列のインデックス、README の該当節、R-060 の扱いを決める

## B-252 [todo|P3] PostgreSQL 向けで、接頭辞のない列のインデックスと接頭辞つきの主キーが btree の行サイズの上限に当たるかを調べる
- 概要: B-142 の別件。MySQL の鍵の上限（3,072 バイト）は PostgreSQL の btree の上限（単独列 2,692 バイト、複数列は合計）より大きく、接頭辞のない列（例: `utf8mb4` の `VARCHAR(700)`）のインデックスや、接頭辞つきの主キーで、復元が止まるかを実機で確かめ、結果と案を設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。確かめる列の型・文字集合・大きさ、`--target postgres` の出力での復元、案の比べ方を決める

## B-253 [todo|P3] `--target sqlite` の CHECK 制約で、SQLite の比較が MySQL と違う列（`_ci` の文字列、ENUM / SET と数値）の扱いを決める
- 依存: B-147
- 概要: B-147 のレビューで出た範囲外の指摘。(1) 大文字小文字を区別しない（`_ci`）照合順序の文字列列を `=` / `IN` / `<>` で比べる式（例: `CHECK (code IN ('A','B'))` と値 `a` の行）は、MySQL は通し、SQLite は byte 比較で拒むので、復元が止まる。今は警告つきで出している。(2) ENUM / SET 列を数値と比べる式は、MySQL は添字・ビットで、SQLite は文字列のラベルで比べるので、同じく復元が止まりうる。今は検査していない。出さずに理由つきで警告するか、列に `COLLATE NOCASE` を付けるかを決める。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。(1) と (2) それぞれの扱い（出さない、`COLLATE NOCASE`、警告のまま）と、PostgreSQL 向け（B-148）に同じ判断を使うかを決める

## B-254 [todo|P3] `mysqldance check` を TiDB で動くようにする
- 概要: TiDB は `START TRANSACTION READ ONLY` を error 1235（noop function）で拒否するので、`check` が C01 の前に失敗する（B-149 のレビューで判明。README の TiDB 節に記載済み）。読み取り専用の開始を TiDB では別の文に替える（または 1235 を許容する）方針を決め、`task test:integration:tidb` で `TestInspect*` を skip せず通す。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。TiDB での読み取り専用の開始の扱いを決める
  - [ ] TiDB v8.5.7 で `mysqldance check` が C01 を含む結果を返し、`TestInspect*` の TiDB 向け skip を外す

## B-255 [todo|P3] ルーチンとイベントの見出しの DB 名の修飾が、MariaDB / 5.7 で返るかを確かめる
- 概要: B-152 はトリガーの見出しの DB 名を取り除く（MariaDB / 5.7 は `SHOW CREATE TRIGGER` を書かれたまま返すため）。ルーチンとイベントの見出し（`CREATE PROCEDURE db.p` など）は書き換えておらず、同じなら別の DB 名で復元したとき元の DB に作られる。B-154 のレビューで出た範囲外の指摘。確かめた結果は設計書 11 節に書く。
- 受け入れ条件:
  - [ ] MariaDB 10.11 / 11.4 と MySQL 5.7 で、DB 名つきで作った procedure / function / event の `SHOW CREATE` が修飾を返すかを確かめ、設計書 11 節に記録する
  - [ ] 返すサーバーがあれば、見出しの修飾を取り除く実装を別の項目として積む（返さなければ、そう記録して終わる）

## B-256 [todo|P3] JSON Lines 形式の出力（`--format jsonl`）を設計して実装する
- 依存: B-075
- 概要: 設計書 16.6 の案で、差分の局所性と Git の差分の読みやすさをそのまま満たせ、標準ライブラリだけで書ける形式。B-155（DuckDB）と B-156（ClickHouse）が、専用の writer を足すかどうかを決める判断材料になる。`--format sql|jsonl`（既定 `sql`）と `schema.json`、ファイル名、`--rows-per-file` との関係を決める。大きい場合は実装を分ける。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。`--format` と `--target` の関係、`schema.json` の形、型の欠落のない表し方（16.4）、1 PR に収まる分け方を決める

# Done

## B-003 [done|P2] 複数 DB を 1 つのスナップショットで読む
## B-004 [done|P2] 出力をアトミックにする
## B-005 [done|P2] 非トランザクションテーブル（MyISAM など）の一貫性を確保する
## B-009 [done|P2] 巨大テーブルを主キー範囲で分割して出力する
## B-012 [done|P1] TLS で MySQL に接続できるようにする
## B-013 [done|P2] 出力ファイルのパーミッションを指定できるようにする
## B-014 [done|P2] SIGTERM を処理し、終了時のクリーンアップを確実にする
## B-015 [done|P3] 接続と読み取りのタイムアウトを設定できるようにする
## B-016 [done|P2] FLOAT / DOUBLE のラウンドトリップ精度を検証する
## B-017 [done|P3] 行の整形とハッシュの割り当てを減らす
## B-018 [done|P3] 文字列キーの ORDER BY がインデックスを使えない影響を測る
## B-019 [done|P3] テーブルごとのクエリ数を減らす
## B-020 [done|P2] 重複した `quoteIdent` を 1 か所にまとめる
## B-021 [done|P2] `Snapshot` の隠れた状態をなくす
## B-023 [done|P3] 別の DB を参照するビューの復元順を検証する
## B-024 [done|P3] パスワードファイルのパーミッションを検査する
## B-025 [done|P1] GitHub Actions で lint とテストを実行する CI を作る
## B-026 [done|P1] CI で MySQL 8.0 / 8.4 に対する統合テストを実行する
## B-027 [done|P2] タグでリリースする workflow を作る
## B-028 [done|P3] コンテナイメージを GitHub Container Registry に公開する
## B-029 [done|P3] カバレッジを GitHub Pages で公開する
## B-030 [done|P3] 手動実行の自動修正・依存更新 workflow を作る
## B-032 [done|P2] goreleaser の設定ファイルを作る
## B-033 [done|P2] `source` が型付きのレコード値を返すようにする
## B-034 [done|P2] ライタをインターフェースにして差し替えられるようにする
## B-035 [done|P2] PostgreSQL 向けの出力に対応する
## B-036 [done|P2] SQLite 向けの出力に対応する
## B-037 [done|P2] MariaDB の MySQL との差異を実機で確かめる
## B-038 [done|P2] MariaDB に対応する
## B-039 [done|P2] MySQL 5.7 の 8.0 との差異を実機で確かめる
## B-040 [done|P2] MySQL 5.7 に対応する
## B-041 [done|P2] 複数接続で同一スナップショットを揃える方式を実機で検証する
## B-042 [done|P2] テーブル単位の並列取得に対応する
## B-043 [done|P2] 並列取得の出力が決定的であることをテストする
## B-044 [done|P2] キーのあるテーブルを行ストリームで書き出す
## B-045 [done|P3] キーのないテーブルを外部ソートで扱う
## B-046 [done|P2] トリガーをダンプする
## B-047 [done|P3] ストアドルーチンをダンプする
## B-048 [done|P3] イベントをダンプする
## B-049 [done|P3] `source.go` を役割ごとのファイルに分ける
## B-050 [done|P3] `dumpDB` を段階ごとの関数に分ける
## B-051 [done|P3] テスト用のグローバル変数を `Options` に置き換える
## B-052 [done|P2] ロガーを標準の `log/slog` にする
## B-053 [done|P3] 進捗を `slog` で出力する
## B-054 [done|P2] 動作確認用のサンプルデータを作る
## B-055 [done|P2] 性能測定用の大量データを作る
## B-056 [done|P2] 複数 DB の指定を、出力に触る前にすべて検証する
## B-057 [done|P2] FLUSH TABLES WITH READ LOCK の待ち時間に上限を設ける
## B-058 [done|P3] INSERT の区切りのハッシュを混ぜて、偶数の RowsPerInsert でも偏らないようにする
## B-059 [done|P2] FLOAT と -0 を復元後も同じビットに戻るように出力する
## B-060 [done|P2] 統合テストの接続先ホストを環境変数で指定できるようにする
## B-061 [done|P3] `go install` でも `--version` が意味のある値を出すようにする
## B-062 [done|P3] SQLite 向けの出力でビューを変換する
## B-063 [done|P3] SQLite 向けの出力で、外部キーの参照先が UNIQUE / 主キーでないときに警告する
## B-064 [done|P3] PostgreSQL 向けの出力でビューを変換する
## B-065 [done|P3] PostgreSQL 向けの出力で、別の DB を参照する外部キーを出力する
## B-066 [done|P2] 5.7 のゼロ日付の既定値を 8.x へ復元できるようにする
## B-067 [done|P2] README に互換性の表（読み出し元 × 出力形式 × 復元先）を書く
## B-068 [done|P2] PostgreSQL の複数の版で統合テストを実行する
## B-069 [done|P2] SQLite の復元を `sqlite3` コマンドで確かめる
## B-070 [done|P3] TiDB を読み出し元・復元先にできるか調べる
## B-071 [done|P3] CockroachDB を `--target postgres` の復元先にできるか調べる
## B-072 [done|P3] DuckDB に今の出力を復元できるか調べる
## B-073 [done|P3] ClickHouse 向けの出力に必要な対応を調べる
## B-074 [done|P3] StarRocks / Doris を読み出し元・復元先にできるか調べる
## B-075 [done|P3] ファイル形式（CSV / JSON Lines / Parquet）の出力を設計する
## B-076 [done|P3] libSQL / Cloudflare D1 に SQLite 向けの出力を復元できるか調べる
## B-077 [done|P3] 互換 DBMS の検証用コンテナを起動するタスクを作る
## B-078 [done|P2] 読み出し元の互換性を検査し、推奨オプションを示す機能を設計する
## B-079 [done|P2] MySQL 5.6 と 5.7 の差異を調べる
## B-080 [done|P3] MySQL 5.5 と 5.6 の差異を調べる
## B-081 [done|P2] `latin1` の列に入った UTF-8 の扱いを設計する
## B-082 [done|P3] TLS の下限を下げるオプションを設計する
## B-083 [done|P2] ダンプの差分の要約を出す機能を設計する
## B-084 [done|P3] git との連携（commit と履歴の整理）を設計する
## B-085 [done|P3] アーカイブと圧縮の出力を設計する
## B-086 [done|P3] 復元用ファイルにクライアントコマンドを通さないサンドボックスを足す
## B-087 [done|P2] 最終エラーを `slog.Error` で出す
## B-088 [done|P2] 接続・スナップショット・ロックの方式をログに出す
## B-089 [done|P3] 削除したファイルをログに出す
## B-090 [done|P3] 警告に `table` 属性を付ける
## B-091 [done|P3] 完了時の要約を `Info` で出す
## B-092 [done|P3] PostgreSQL 向けの出力で `-0` と `FLOAT` が復元後も同じビットに戻るか確かめる
## B-093 [done|P3] SQLite 向けの出力で `-0` と `FLOAT` が復元後も同じビットに戻るか確かめる
## B-094 [done|P2] `TestLockTimeout/jobs=2` が CI で間欠的に失敗するのを直す
## B-095 [done|P2] MySQL 5.6 に対応する
## B-096 [done|P2] PostgreSQL 向けの出力で、長すぎるインデックス名を決定的に短縮する
## B-097 [done|P2] PostgreSQL 向けの出力で、長すぎる外部キー制約名を決定的に短縮する
## B-098 [done|P3] PostgreSQL 向けの出力で、長すぎるテーブル名を決定的に短縮する
## B-099 [done|P3] PostgreSQL 向けの出力で、長すぎる列名を決定的に短縮する
## B-100 [done|P3] PostgreSQL 向けの出力で、`pg_` で始まる DB 名のスキーマ名を指定できるようにする
## B-101 [done|P2] 255 バイトを超える出力ファイル名を決定的に短縮する
## B-102 [done|P3] 大文字小文字だけが違う名前を、オプトインで衝突しないファイル名にする
## B-103 [done|P3] `DELIMITER` で始まる行を含むトリガーの出力方法を調べる
## B-104 [done|P3] FLUSH TABLES WITH READ LOCK の権限の説明に `FLUSH_TABLES` を加える
## B-105 [done|P3] `latin1` の列に入った Shift_JIS / EUC-JP など UTF-8 以外の文字コードの扱いを調べる
## B-106 [done|P2] MySQL 5.7.44 で `TestTriggers` と `TestTriggersRoundTrip` が失敗するのを直す
## B-107 [done|P3] MySQL 5.7 で、DB 名で修飾して書かれたトリガーの出力を修飾なしにする
## B-108 [done|P3] 読み取りタイムアウトで切れたときの原因を、Open の後の失敗にも示す
## B-109 [done|P3] 接続タイムアウトを `--jobs` の追加接続の確立にも効かせる
## B-110 [done|P3] 権限がなくてサーバーが列挙しないトリガー・ルーチンを黙って落とさない
## B-111 [done|P3] `--definer=strip|keep` でビュー・トリガー・ルーチン・イベントの DEFINER を選べるようにする
## B-112 [done|P3] `--sql-security=keep|invoker` でビュー・ルーチンの `SQL SECURITY` を書き換えられるようにする
## B-113 [done|P3] SQLite 向けのビューの注意の警告を、列の型と照合順序を使って正確にする
## B-114 [done|P3] SQLite 向けの出力で、親テーブルが出力されない外部キーを警告して落とす
## B-115 [done|P3] 調査: PostgreSQL 向けのビューの静的検査で、式の型を推論するか、検査を広げるかを決める
## B-116 [done|P2] ストアド関数を呼ぶビューを復元できるようにする
## B-117 [done|P3] ドライバのログを `slog` に通す
## B-118 [done|P3] `utf8mb4` に変換できない文字が `?` に化けるかを調べる
## B-119 [done|P2] `--exclude-table` でテーブルを出力から外せるようにする
## B-120 [done|P3] `--no-data-table` でテーブルのスキーマだけを出力できるようにする
## B-121 [done|P3] ダンプの判定を「全部を返す関数」と「先頭を返す包み」に分ける
## B-122 [done|P3] `mysqldance check` の骨組みを作る
## B-125 [done|P3] `--latin1-as-utf8` の指定の解析と検証を実装する
## B-126 [done|P3] `--latin1-as-utf8` で指定した列をバイト列のまま読んで書く
## B-129 [done|P3] 差分の要約のための、行の比較の部品を作る
## B-130 [done|P3] 差分の要約のために、前回のファイルを単位に振り分ける
## B-131 [done|P3] 差分の要約を `dump.Run` に組み込む
## B-133 [done|P3] `--defaults-file` で接続情報を読めるようにする
## B-134 [done|P3] フラグを DB 名の後ろにも書けるようにする
## B-135 [done|P3] MySQL 9.x の 8.4 との差異を調べる
## B-136 [done|P3] MySQL 向けのデータファイルをトランザクションで包む効果を測る
## B-137 [done|P3] `--jobs` で、大きいテーブルから先に読む
## B-138 [done|P2] 同じ出力先への並行実行を、出力ディレクトリのロックで拒否する
## B-139 [done|P2] リポジトリに LICENSE を置く
## B-140 [done|P2] 本物の `mysql` クライアントで復元する統合テストを足す
## B-141 [done|P3] MySQL 5.7 でも `show_create_table_verbosity` を固定する
## B-142 [done|P3] PostgreSQL 向けの接頭辞インデックスの出力方法を調べる
## B-143 [done|P3] 却下した指摘の台帳の ID の重複と古い理由を直す
## B-144 [done|P2] 長い文字列キーの `ORDER BY` が `max_sort_length` で切れないよう、セッションで最大に固定する
## B-145 [done|P3] 読み出しの失敗後に `rows.Close()` が残りを読み捨てる時間とロックの保持を測る
## B-146 [done|P3] コメントの言い過ぎと、台帳の根拠が弱い項目を直す
## B-147 [done|P3] `--target sqlite` で CHECK 制約を出力する
## B-148 [done|P3] `--target postgres` で CHECK 制約を出力する
## B-149 [done|P3] TiDB を読み出し元にできるようにする（`--jobs 1`）
## B-150 [done|P3] CockroachDB を `--target postgres` の復元先として統合テストに入れる
## B-151 [done|P2] MariaDB 10.11 / 11.4 の統合テストで失敗する 6 件の原因を調べる
## B-152 [done|P2] MariaDB で DB 名つきで作ったトリガーの出力から DB 名を取り除く
## B-153 [done|P2] MariaDB の統合テストの前提を MariaDB に合わせて直す
## B-154 [done|P3] トリガー・ルーチン・イベントの本体にある DB 名の修飾を警告する
## B-165 [done|P2] マスク: ルールファイルと salt を読み込んで検証する（`internal/mask`）
## B-166 [done|P2] マスク: 読んだ行を書き出す前に変換する仕組みと、固定値・NULL 化の変換
## B-167 [done|P2] マスク: 長さと文字種を保つ決定的な変換（`hash_keep_shape`）
## B-168 [done|P2] マスク: 変換で UNIQUE 制約が壊れる場合を検出してエラーにする
## B-169 [done|P2] マスク: JSON 列の指定したパスだけを変換する
## B-170 [done|P2] マスク: 外部キーの親子で同じ値にする（`domain`）
## B-171 [done|P2] マスク: 主キーを変換したときの行の並びを決める
## B-172 [done|P2] マスク: ルールごとの当たり行数を報告し、当たらないルールを警告する（`--strict-rules`）
## B-176 [done|P2] スキャン: gitleaks / betterleaks 互換の設定ファイルを読み込んで、値に当てる（`internal/scan`）
## B-177 [done|P2] スキャン: `scan` サブコマンドで列の値を検査し、検出した場所を報告する
## B-178 [done|P2] スキャン: JSON 列は葉ごとに検査し、パスで報告する
## B-179 [done|P2] スキャン: マスクのルールで覆われていない検出を「未マスク」として報告する（`--check`）
## B-180 [done|P2] スキャン: 個人情報を値から検出する組み込みルール集（メール・電話・郵便番号・カード・マイナンバー・IP）
## B-181 [done|P2] スキャン: 氏名・住所などを列名から推定する組み込みルール集
## B-184 [done|P2] マスク: ルールに判断のない列があればエラーにする（`--strict-columns`、`keep` ルール）
## B-185 [done|P2] マスク: メールアドレスの変換でドメインを予約ドメインに固定する（`hash_email`）
## B-187 [done|P2] マスク: 別の列の変換結果から導く列（派生列）の変換
## B-188 [done|P2] マスク: 自由記述の中の一致した部分だけを、gitleaks 互換ルールで置き換える
## B-196 [done|P2] k の測定: 準識別子の列の組で、k の最小値と k 未満の行数を報告する
## B-201 [done|P2] 調査: 行ごとの変換（HMAC、JSON の解釈）がダンプ時間とメモリに与える影響を測る
## B-202 [done|P2] 表の読み出し中に、一定時間ごとの進捗を `INFO` ログで出す
## B-203 [done|P2] 端末のときにプログレスバーを描く（`--progress auto|bar|log|none`）
## B-204 [done|P2] スキャン: gitleaks の標準ルール集を同梱し、`[extend] useDefault = true` に対応する
## B-206 [done|P2] スキャン: 許可リストが検出を取りこぼす 2 つの場合（`paths` と `regexTarget = "line"`）を決める
## B-223 [done|P2] git 世代: `--git-commit` と `--git-push` で、日次ブランチに世代を記録して push する（第 1 段階）
## B-224 [done|P2] git 世代: `--keep-daily N` で、保持数を超えた日次ブランチをローカルとリモートから消す（第 2 段階の 1）
## B-225 [done|P2] git 世代: `--keep-weekly M` で週次ブランチ（`weekly/YYYY-Www`）を作り、保持数を超えた週次を消す（第 2 段階の 2）
## B-226 [done|P3] git 世代: 第 1 段階の最終レビューで先送りした 5 点を直す
## B-233 [done|P2] 文字集合に割り当てのない符号の値を、読み出しで生のバイト列として持つ
## B-234 [done|P2] `--target mysql` で、往復できない値を文字集合つきの 16 進リテラルで出力する
## B-235 [done|P2] `--target sqlite` / `postgres` で、往復できない値をエラーにし、置き換えを指定できるようにする
## B-244 [done|P2] `--jobs` で、書き出しの警告を表の順に出す
## B-250 [done|P2] `TestProgressRecordEveryInterval` が不安定なのを直す
