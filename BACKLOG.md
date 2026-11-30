# Backlog

## B-123 [todo|P3] `mysqldance check` に構造の検査を足す
- 依存: B-122
- 概要: 設計書 13.9 の 3。カタログと変数だけで分かる検査（C03 から C08、C10、C13、C16）を足す。行は読まない。
- 受け入れ条件:
  - [ ] C03 から C08、C10、C13、C16 が、13.4 の表の重大度と推奨で報告される
  - [ ] 変数のない版（`show_create_table_verbosity` など）では、その項目を出さない
  - [ ] 8.0 / 8.4 の統合テストで、各項目が該当する DB と該当しない DB の結果を確かめる
  - [ ] README の `check` の節に項目の一覧を書く

## B-124 [todo|P3] `mysqldance check` に値の検査を足す
- 依存: B-122
- 概要: 設計書 13.9 の 4。行を読む検査（C09 のゼロ日付、C11 の `--target` に入らない値）と、それを省く `--no-scan` を足す。C11 の判定は、行をダンプと同じライタの変換に通して行う（13.7）。
- 受け入れ条件:
  - [ ] C09 と C11 が、表と列ごとの件数つきで、13.4 の重大度で報告される
  - [ ] C11 の結果が、同じ DB を `--target postgres` でダンプしたときの成否と一致することをテストで確かめる
  - [ ] `--no-scan` を付けると行を読まず、省いた項目が出力から分かる
  - [ ] README の `check` の節を更新する

## B-125 [ready|P3] `--latin1-as-utf8` の指定の解析と検証を実装する
- 概要: 設計書 14 節の実装の 1 つ目（14.7 の 1）。`--latin1-as-utf8 DB.TABLE.COLUMN`（`*` を含む形は 14.3 のとおり）を解析し、一致する列がない指定と、`latin1` 以外の列への指定をエラーにする。この項目では値の読み方は変えないので、フラグは利用者に見せない（ヘルプと README に出すのは B-126）。
- 仕様:
  - 決定: 表名や列名に `.` を含むものは、最初の実装では指定できない。README の該当節と設計書 14.3 に、できないことを書く。分け方は `--exclude-table` と同じ規則（`mask.SplitKey`: DB 名は最初の `.` まで、列名は最後の `.` から後ろ、表名は残り）に揃える。
  - 前提: フラグは登録するが、ヘルプ（`cmd/mysqldance/main.go` の手書きの usage）には出さない。B-126 でヘルプと README に出す。値を読み方に使うのは B-126 で、この項目では解析と照合だけ。
  - 前提: 列への照合は、カタログを読んだあと、出力先に触る前に行う。`latin1`（と別名）の判定は `information_schema.COLUMNS.CHARACTER_SET_NAME` で、B-233 が先に入っていれば `listColumns` の読み方を再利用し、無ければこの項目で足す。
  - 前提: `*` は `latin1` の列を意味するので、`latin1` 以外の列に当たったときは飛ばす。指定が何にも一致しない、`latin1` 以外の列を名指しした、`*` を含む指定で `latin1` の列が 1 つもなかった、はエラー（設計書 14.3）。
- 受け入れ条件:
  - [ ] 指定の解析と、列への照合が 14.3 のとおりに動く（単体テスト）
  - [ ] 一致する列がない指定、`latin1` 以外の列への指定は、出力先に触る前にエラーになる
  - [ ] 指定しない実行の出力は変わらない
  - [ ] `--latin1-as-utf8` はヘルプに出ない（README にも書かない。B-126 で出す）

## B-126 [todo|P3] `--latin1-as-utf8` で指定した列をバイト列のまま読んで書く
- 依存: B-125
- 概要: 設計書 14.7 の 2。指定した列を `CAST(col AS BINARY)` で読み、UTF-8 として正しければそのまま文字列として書く。不正な UTF-8 はエラーにする。`--target sqlite` と `postgres` を含む。フラグをヘルプと README に出す。
- 受け入れ条件:
  - [ ] 14.2 の表（id 1 から 8）を入れた DB の統合テストで、指定した列の値が UTF-8 の文字として出力される
  - [ ] 不正な UTF-8 の値は、表・列を示すエラーになり、出力先は変わらない
  - [ ] `--target sqlite` と `postgres` でも同じ値が出力される
  - [ ] 出力が決定的で、並び順と `INSERT` の区切りの扱いが 14.6 のとおりである
  - [ ] README にフラグと、サーバー側の直し方の表（14.2）を書く

## B-127 [todo|P3] `--latin1-as-utf8` で `--target mysql` のスキーマを `utf8mb4` に書き換える
- 依存: B-126
- 概要: 設計書 14.7 の 3。値を UTF-8 として書くなら、列の宣言も `utf8mb4` にしないと復元で `?` に化ける（14 節の結果）。指定した列の文字セットと照合順序を 14.5 の対応表で書き換える。
- 受け入れ条件:
  - [ ] 指定した列の宣言が、14.5 の対応表のとおりに書き換わる
  - [ ] `DEFAULT` / `COMMENT` / `ENUM` に非 ASCII がある列は、14.5 のとおりエラーになる
  - [ ] 8.4 の統合テストで、ダンプして復元した値が正しい文字になる
  - [ ] README を更新する

## B-128 [todo|P3] `mysqldance check` に `latin1` の列の UTF-8 の検出（C12）を足す
- 依存: B-123, B-126
- 概要: 設計書 13.9 の 5、14.7 の 4。`latin1` の列で非 ASCII を含むものを、14.4 の集計問い合わせで 4 つに分類して報告し、`--latin1-as-utf8` を推奨する。
- 受け入れ条件:
  - [ ] 14.4 の 4 つの分類が、13.4 の C12 の重大度で報告される
  - [ ] 非 ASCII のない列は何も出さない
  - [ ] `--no-scan`（B-124）があれば、それに従って省かれる。無ければ常に実行する
  - [ ] README の `check` の節を更新する

## B-129 [ready|P3] 差分の要約のための、行の比較の部品を作る
- 概要: `--summary`（設計書 15 節）の実装の 1 つ目（15.7 の 1）。2 本の行の流れを比べて、追加と削除の数と `exact` を返す、DB に触れないパッケージを足す。行末の `,` / `;` の正規化と、窓つきの同時走査（15.4）を含む。
- 仕様:
  - 前提: 新しいパッケージ `internal/summary`。DB・ファイルシステムに触れず、2 つの `io.Reader` を受け取って、追加数・削除数・`exact` を返す。
  - 前提: 窓は設計書 15.4 の既定（65,536 行から始め、上限 1,000,000 行まで倍にする）。行ごとに保持するのは FNV-1a 64 ビットのハッシュと長さだけ。行の読み出しは `bufio.Scanner` の行の長さの上限に頼らず、数 MB の行を扱える形にする。
  - 前提: ファイル単位の「速い道」（サイズとバイト列が同じなら `unchanged`）は B-131 で入れる。この項目は 2 本の行の流れの比較だけ。
- 受け入れ条件:
  - [ ] 行末の `,` / `;` を除いて比べ、15.2 の模擬（本物の `datafile.Stream` の出力）で +2 −2 になる
  - [ ] 窓を超えたときは `exact: false` を返し、メモリが入力の大きさによらない
  - [ ] 長い行（数 MB）、空の流れ、片方だけの流れのテストがある

## B-130 [ready|P3] 差分の要約のために、前回のファイルを単位に振り分ける
- 概要: 設計書 15.7 の 2。`naming` に、ファイル名からテーブル名と部品の番号を取り出す関数を足し、前回の出力ディレクトリのファイルを単位（`schema` / `data` / `triggers` など。15.2）に振り分ける。対象のファイルは `removeStale` と同じ `ownedEntries` で決める。
- 仕様:
  - 前提: ファイル名からテーブル名と部品の番号を取り出す関数は `internal/naming` に足す。単位への振り分けは `internal/dump` の `ownedEntries`（`dump.go`）が返す名前から作り、`removeStale` が消す・残すファイルと同じ集合を対象にする。
  - 前提: 単位は設計書 15.2 のとおり（`schema` / `data` / `triggers` など）。この項目では比較はしない（B-131）。
- 受け入れ条件:
  - [ ] ファイル名からテーブル名と番号を取り出す関数が、短縮された名前と分割された名前を扱う（単体テスト）
  - [ ] 「要約に出るファイル」と「commit が変えるファイル」が一致することをテストで確かめる
  - [ ] ダンプの出力は変わらない

## B-131 [todo|P3] 差分の要約を `dump.Run` に組み込む
- 依存: B-129, B-130
- 概要: 設計書 15.7 の 3。全ファイルを書き終えた後、commit の前に、前回のファイルを読み取りだけで比べる。結果は `Options` のコールバックで返す。比較の失敗は commit の前の失敗として扱う（15.6）。
- 受け入れ条件:
  - [ ] 要約を求めた実行で、単位ごとの状態（added / removed / changed / unchanged）と行数が返る
  - [ ] 比較が失敗すると、前回のダンプが残り、一時ファイルが消える
  - [ ] 要約を求めない実行は、前回のファイルを読まず、出力も所要時間も変わらない
  - [ ] 結果は commit が成功した後にだけ渡される

## B-132 [todo|P3] `--summary` と `--summary-format` を足す
- 依存: B-131
- 概要: 設計書 15.7 の 4。`--summary`（既定は出さない）で、人が読む表を標準出力に出す。`--summary-format json` で JSON Lines にする（15.3、15.5）。終了コードは変えない。
- 受け入れ条件:
  - [ ] `--summary` で 15.3 の表が標準出力に出て、`--summary-format json` で JSON Lines になる。不正な値は使い方のエラー
  - [ ] 失敗した実行では要約が出ない
  - [ ] 付けない実行では、標準出力に何も出ない
  - [ ] README の使い方と「Failure handling」を更新し、`--version` 以外で標準出力を使うことを書く

## B-133 [ready|P3] `--defaults-file` で接続情報を読めるようにする
- 概要: 設計書 7 節は「接続情報の受け渡しは mysqldump に倣う」とするが、今は `--password-file` と `MYSQL_PWD` だけで、`~/.my.cnf` を使う運用に合わない。`--defaults-file FILE` を足し、`[client]` と `[mysqldance]` の節の `host` / `port` / `user` / `password` / `socket` を読む。コマンドラインのフラグが優先する。指定しないときに `~/.my.cnf` を自動で読むことはしない（実行する環境で出力が変わらないようにする）。
- 仕様:
  - 決定: パスワードの優先順位は `--password-file` > `MYSQL_PWD` > `--defaults-file` の `password`。`host` / `port` / `user` / `socket` は、コマンドラインに明示したフラグ（`fs.Visit` で分かる）が設定ファイルの値より優先する。
  - 決定: 接続フラグ（`cmd/mysqldance/readflags.go` の `readFlags`）を持つ全サブコマンド（ダンプ本体、`scan`、`scan-k`、将来の `check`）で使える。パスワードの読み取り（`scank.go` の関数）に、設定ファイルの値を最後の候補として足す。
  - 前提: 書式は MySQL の option file の部分集合: `[group]`、`key = value`、`#` と `;` の行頭の注釈、値を `"` / `'` で囲む形。`[client]` の後に `[mysqldance]` を読み、後の節が優先する。読まない節とキーは無視する。`!include` / `!includedir` は読まずに無視する。キーの `-` と `_` は同じとして扱う。
  - 前提: `~/.my.cnf` は自動で読まない（指定したファイルだけ）。
- 受け入れ条件:
  - [ ] `--defaults-file` の `[client]` と `[mysqldance]` の `host` / `port` / `user` / `password` / `socket` が使われ、後の節とフラグが優先する
  - [ ] 読めないファイル、書式の誤りはエラーになる。対応しないキーは無視する（mysql クライアント用の設定と共用できるようにする）
  - [ ] group / others が読めるファイルは、`--password-file` と同じ警告になる。パスワードはログに出ない
  - [ ] `--password-file`、`MYSQL_PWD` との優先順位を README に書く（`--password-file` > `MYSQL_PWD` > 設定ファイル）
  - [ ] ダンプ本体、`scan`、`scan-k` のどれでも `--defaults-file` が使える

## B-134 [ready|P3] フラグを DB 名の後ろにも書けるようにする
- 概要: Go の標準の `flag` は最初の位置引数で解析を止めるので、`mysqldance -o out db --jobs 4` の `--jobs` は DB 名として扱われ、「DB が見つからない」という分かりにくいエラーになる（README の Limitations にある制限）。位置引数とフラグを混ぜて書けるようにする。`--` の後は全て DB 名として扱う。
- 仕様:
  - 決定: 接続フラグを持つ全サブコマンド（ダンプ本体、`scan`、`scan-k`、将来の `check`）で、フラグと位置引数を混ぜて書ける。共通の解析の部品（`cmd/mysqldance`）にして、各サブコマンドの `FlagSet` を渡す。
  - 前提: 解析は `fs.Parse` を、位置引数を 1 つ取り出すたびに繰り返す形にする。`--` が来たら、残りは全て位置引数（`-` で始まっても）。`-` だけの引数は位置引数。`fs.Parse` は `--` を取り除くので、取り除かれたかは `fs.Args()` の長さで見分ける。
  - 前提: 同じフラグを繰り返したときと、`-h` / `--help` の動作は、今のまま（最後の値が勝つ。ヘルプは終了コード 0）。
- 受け入れ条件:
  - [ ] フラグを DB 名の前・間・後ろのどこに書いても同じ結果になる
  - [ ] `--` の後の引数は、`-` で始まっていても DB 名になる
  - [ ] 今の書き方（フラグが先）の解釈は変わらない
  - [ ] ダンプ本体、`scan`、`scan-k` のどれでも同じ書き方ができる
  - [ ] README の Usage と Limitations、ヘルプの文を更新する

## B-135 [ready|P3] MySQL 9.x の 8.4 との差異を調べる
- 概要: README の互換性の表で、MySQL 9.x は Unverified である。9.x には `VECTOR` 型があり、`sqlvalue.Literal` の型の一覧にないので、バイナリの値が文字列リテラルとして書かれるはずである（未確認）。現行の 9.x で、今のバイナリの挙動と 8.4 との差を実機で確かめ、設計書に記録する。コードは変えない。対応の実装は、結果を見てから別項目にする（B-039 の 5.7 と同じ流れ）。
- 前提: 検証は Docker の `mysql:9`（公式イメージ）で行う。
- 仕様:
  - 前提: 検証は Docker の `mysql:9` で行い、確かめた版（`SELECT VERSION()` の値）とイメージの digest を設計書 11 節に書く。タグは動くので、版が変われば結果が変わりうることも書く。
  - 前提: コードは変えない。README の互換性の表は、テストか設計書 11 節の記録の裏が取れた範囲だけ「Tested」にする。この項目の結果で 9.x の行を変えるかは、記録を書いた後に判断する。
- 受け入れ条件:
  - [ ] 現行の 9.x で、`dialect` の全クエリの結果と `SHOW CREATE` の書式を 8.4 と比べる
  - [ ] 既存の統合テストを 9.x に対して実行し、失敗するテストを記録する
  - [ ] `VECTOR` 型の列を、ダンプして復元したときの値の一致を確かめる（`--target mysql`。`sqlite` / `postgres` ではどう失敗するかも記録する）
  - [ ] 結果と、対応する場合の方針を設計書 11 節に書く

## B-136 [ready|P3] MySQL 向けのデータファイルをトランザクションで包む効果を測る
- 概要: PostgreSQL と SQLite 向けのデータファイルは `BEGIN` / `COMMIT` で包むが、MySQL 向けは包まないので、復元では `INSERT` 1 文ごとに commit される。包むと復元が速くなる可能性があるが、全データファイルの内容が変わる（初回に全ファイルの差分が出る）。効果を実機で測り、包む場合の形（`SET autocommit=0` と `COMMIT`、または `START TRANSACTION`）と、非 InnoDB の表・途中で失敗したときの挙動を設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 前提: 測定は `scripts/sample-big` のデータ（B-055）を使う。
- 仕様:
  - 前提: 測定は `task sample:big`（`Taskfile.yml`、`scripts/sample-big/big.sql`。行数は `ROWS` で指定する）で作った 100 万行の表を、`--target mysql` でダンプしたファイルで行う。「包んだ形」は、データファイルの先頭と末尾を手で書き換えて作る（コードは変えない）。
  - 前提: 復元の時間は、同じ MySQL 8.4 のコンテナで、空の DB に対して各 3 回測り、中央値と最小・最大を設計書に書く。
- 受け入れ条件:
  - [ ] 8.4 で、100 万行の表の復元時間を、今の形と、包んだ形（手で書き換えたファイル）で測って記録する（`innodb_flush_log_at_trx_commit` の既定値で）
  - [ ] `docker-entrypoint-initdb.d` と `mysql` クライアントの両方で、包んだ形が復元できることを確かめる
  - [ ] 途中の文が失敗したときに残る行が、今の形とどう違うかを記録する
  - [ ] 結果と、採る場合の形を設計書に書く

## B-137 [ready|P3] `--jobs` で、大きいテーブルから先に読む
- 概要: `writeTables` はテーブルを名前順に読み手へ割り当てる。名前順の最後に巨大なテーブルがあると、他の読み手が先に終わり、最後は 1 本で読むことになる。`TABLE_ROWS` の推定行数の降順（同数は名前順）で割り当てる。出力ファイルの内容と、警告・検査の順序は変えない（検査は今もテーブル順に行う）。
- 仕様:
  - 前提: 読む順は `writeTables`（`internal/dump/dump.go`）が読み手へ割り当てる順で、`source.TableInfo.ApproxRows` の降順、同数は名前順（安定させる）。割り当ての順だけを変え、ファイルの内容、警告と検査の順序は今のまま（名前順）。
  - 前提: `ApproxRows` は `TABLE_ROWS` の推定値で、InnoDB では大きくずれうる。ずれても出力は変わらず、読む順が最適でないだけである。
- 受け入れ条件:
  - [ ] 読み始める順が、推定行数の降順になる（単体テスト）
  - [ ] 出力が `--jobs 1` とバイト単位で一致する（既存の決定性のテストが通る）
  - [ ] `--jobs 1` の動作は変わらない
  - [ ] README の「Parallel reads」に、読む順を書く

## B-141 [ready|P3] MySQL 5.7 でも `show_create_table_verbosity` を固定する
- 概要: 却下した指摘 R-069 の見直し。5.7 はセッションで `show_create_table_verbosity` を固定しないので、5.7.22 以降でグローバルが `ON` のサーバーは `SHOW CREATE TABLE` に `ROW_FORMAT` が入り、同じスキーマでも出力が変わる（決定性の不変条件に反する）。5.7.21 以前は変数がなく `SET` が失敗するので、版を見分けずに外していた。5.7 では `SET` を送り、`Unknown system variable`（エラー 1193）だけを無視する。
- 仕様:
  - 前提: 5.7 の方言（`internal/source/dialect.go` の `session`）に `SET SESSION show_create_table_verbosity = 0` を足し、その文だけ MySQL のエラー 1193（`Unknown system variable`）を無視する。セッションの文を実行する `pinSession`（`connect.go`）に、文ごとに無視するエラー番号を持たせる。他のエラーは失敗のまま。
  - 前提: 5.6 と MariaDB は変数がないので、今までどおり送らない（8.x と同じく、変数がある版だけ送る）。この項目は 5.7 だけ。5.6 の扱いは変えない。
- 受け入れ条件:
  - [ ] 5.7.44 で、グローバルの `show_create_table_verbosity` が `ON` でも `OFF` でも、スキーマファイルがバイト単位で一致する統合テストがある（失敗するテストを先に書く）
  - [ ] 変数のないサーバーでは、エラー 1193 だけを無視して続行する。他のエラーは失敗にする（単体テスト）
  - [ ] 8.x と MariaDB のセッション設定は変わらない
  - [ ] README の「MySQL 5.7」節、設計書の C08 の記述、台帳の R-069 を更新する

## B-142 [todo|P3] PostgreSQL 向けの接頭辞インデックスの出力方法を調べる
- 概要: 却下した指摘 R-060 の見直し。`--target postgres` は接頭辞インデックス（`KEY(body(100))`）を列全体のインデックスにして警告する。MySQL は TEXT / BLOB のインデックスに接頭辞が必須なので、該当するインデックスは珍しくない。インデックスはスキーマファイル（データより前）で作るので、btree の行サイズの上限を超える値の `INSERT` で復元が止まると思われる（未再現）。また `UNIQUE KEY(col(100))` は先頭 100 文字の一意性で、列全体の UNIQUE とは制約の意味が違う。実機で確かめ、出力の案（`left(col, n)` の式インデックス、TEXT / BLOB のときは警告して落とす、今のまま）を比べて設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 受け入れ条件:
  - [ ] PostgreSQL 17 で、接頭辞インデックスのある TEXT 列に長い値（圧縮が効く値と効かない値）を入れた DB を今の出力で復元し、どの大きさから失敗するかを記録する
  - [ ] UNIQUE の接頭辞インデックスで、MySQL が拒否して PostgreSQL が受け付ける行（またはその逆）があるかを確かめる
  - [ ] 式インデックスの案で、文字数とバイト数の違い（文字列型とバイナリ型）と、復元できることを確かめる
  - [ ] 案の比較と採る方針を設計書 11 節に書く。SQLite 向けの同じ扱い（B-036）に影響するかも書く

## B-143 [todo|P3] 却下した指摘の台帳の ID の重複と古い理由を直す
- 概要: `docs/review-decisions.md` で、R-103・R-104・R-105・R-188 がそれぞれ 2 つの項目に使われている（R-160 は欠番）。コードのコメントは `R-NNN` で台帳を参照するので、どちらを指すか分からない。後から入った側を最大 ID + 1 から採番し直し、コードと文書の参照を付け直す。あわせて、理由が古くなった R-152（「SQLite と PostgreSQL のライタはビューを出力しない」は B-062 / B-064 で成り立たない。別の DB を読むビューは `internal/writer/sqliteview.go` の `writeViews` が理由つきで落とす）と、それを引く `internal/writer/mysql.go` のコメントを今の挙動に合わせる。挙動は変えない。
- 受け入れ条件:
  - [ ] 台帳の `R-NNN` が全て一意になる。欠番は再利用しない
  - [ ] コード・設計書・`BACKLOG.md` の `R-NNN` の参照が、採番し直した後の正しい項目を指す
  - [ ] R-152 と `internal/writer/mysql.go` のコメントが、今の挙動を説明している
  - [ ] 出力とテストは変わらない

## B-145 [todo|P3] 読み出しの失敗後に `rows.Close()` が残りを読み捨てる時間とロックの保持を測る
- 概要: 却下した指摘 R-084 の見直し。`EachRow` は失敗で戻るときに `rows.Close()` が結果の残りを読み捨て、それが終わるまで `eachTable` は他の読み出しを取り消さない。グローバル読み取りロック（非 InnoDB のテーブルがあるとき、または `--jobs` が 2 以上のとき）を持つ間、書き込みエラーや値のエラーの後も、残りの全走査が終わるまでソース側の書き込みが止まる。Ctrl-C は ctx の取り消しで接続が切れるので当たらない。R-084 の「100 万行は数秒」は小さいデータの見積もりで、測っていない。読んだ範囲で `dump` は失敗後に `Snapshot` を再利用せず、「同じ接続が使える」性質を使うのは `TestEachRowStopsOnCallbackError` だけ。大きいテーブルで測り、案（失敗時に接続を捨てる、読み出しだけ取り消す、今のまま）を比べて設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 受け入れ条件:
  - [ ] 数千万行のテーブルで、書き込みの失敗を注入してから `dump.Run` が戻るまでの時間と、その間ロックが保たれることを記録する
  - [ ] `dump` に、失敗した `EachRow` の後で同じ `Snapshot` を使う経路があるかを調べて書く
  - [ ] 案の比較と採る方針を設計書に書き、R-084 を見直す

## B-147 [todo|P3] `--target sqlite` で CHECK 制約を出力する
- 概要: 今は CHECK 制約を出さず、制約ごとに警告している。ビューの許可リスト（`--target sqlite` の節）と同じ方式で式を検査し、通る式の制約を `CREATE TABLE` の中に `CONSTRAINT 名 CHECK (式)` で出す。通らない式（MySQL 固有の関数など）は、今の警告のままにする。結果が MySQL と変わりうる式（文字列の比較など）には、ビューと同様に警告を付ける。
- 受け入れ条件:
  - [ ] 許可リストを通る式の CHECK 制約（列とテーブルの両方）が `CREATE TABLE` に出る
  - [ ] 許可リストを通らない式は出さず、理由を警告に書く
  - [ ] MySQL 8.0 と MariaDB の出力を SQLite で読み込み、制約に反する行の挿入が失敗する統合テストがある
  - [ ] README の SQLite の節（出力しないものの一覧を含む）を更新する

## B-148 [todo|P3] `--target postgres` で CHECK 制約を出力する
- 概要: 今は CHECK 制約を出さず、制約ごとに警告している。ビューの許可リスト（`--target postgres` の節）と同じ方式で式を検査し、通る式の制約を `<db>.90-constraints.sql` に `ALTER TABLE ... ADD CONSTRAINT 名 CHECK (式)` で出す（データの後に張るので、既存の行が制約に合わないと失敗する）。通らない式は今の警告のままにする。`TINYINT(1)` を数値として使う式など、PostgreSQL が拒む形は出さない。
- 受け入れ条件:
  - [ ] 許可リストを通る式の CHECK 制約が `90-constraints.sql` に出る
  - [ ] 許可リストを通らない式と、PostgreSQL が拒む形は出さず、理由を警告に書く
  - [ ] 制約名が 63 バイトを超えるときは外部キーと同じ規則で短くし、名前の衝突はエラーにする
  - [ ] `task test:integration:postgres`（14〜18）で、出力を読み込み、制約に反する行の挿入が失敗することを確かめる
  - [ ] README の PostgreSQL の節（出力しないものの一覧を含む）を更新する

## B-149 [todo|P3] TiDB を読み出し元にできるようにする（`--jobs 1`）
- 概要: B-070 の調査（設計書 11 節）で、TiDB v8.5.7 は `dialect` を足せば `--target mysql` で読めることが分かった。`tidb` の方言を足し、`pingcap/tidb:v8.5.7` で統合テストを通す。`FLUSH TABLES WITH READ LOCK` が使えないので `--jobs 2` 以上は対象外にし、`@@tidb_snapshot` を使う対応は別項目にする。
- 受け入れ条件:
  - [ ] `dialectFor` が TiDB を判定し、セッション設定・ビュー依存・既定値の式（`CURRENT_TIMESTAMP`）の読み方を設計書の方針どおりにする
  - [ ] `--jobs 2` 以上と、ロックが必要な場合のエラーが、TiDB では理由が分かるメッセージになる
  - [ ] 専用の統合テストのタスク（`task test:integration:tidb`。`test:integration` の既定には含めない）で、ダンプと、MySQL 8.4 への復元・データの一致が通る
  - [ ] README の Compatibility の表と、CHECK・降順・`INVISIBLE` の注意を更新する

## B-150 [todo|P3] CockroachDB を `--target postgres` の復元先として統合テストに入れる
- 概要: B-071 の調査（設計書 11 節）で、`--target postgres` の出力は CockroachDB v26.4.0 に、コードを変えずに復元でき、行数と値が MySQL 8.4 と一致した。手作業の記録を自動テストにし、README の表を「Tested」にできるようにする。`TestPostgres*` のうち、PostgreSQL 固有の確認（後片付けの `DROP DATABASE ... WITH (FORCE)`、`integer` の型名、`pg_constraint.confdeltype`、`pg_constraint` がクラスタ全体を見ること）は、CockroachDB で読み替えるか skip する。
- 受け入れ条件:
  - [ ] 専用のタスク（`task test:integration:cockroach`。`cockroachdb/cockroach` のタグを固定する。`test:integration` の既定には含めない）で、`TestPostgres*` のうち CockroachDB で意味のあるものが通る
  - [ ] CockroachDB で読み替えた確認と、skip した確認を、テストの中に理由つきで残す
  - [ ] README の Compatibility の表の CockroachDB の行を、テストの結果に合わせる

## B-154 [todo|P3] トリガーの本体にある DB 名の修飾の扱いを決める
- 依存: B-152
- 概要: B-152 はトリガーの見出しの DB 名だけを取り除く。本体の `INSERT INTO db.log ...` や `db.fn()` は書かれたまま出るので、別の DB 名に復元すると、元の DB を指し続ける。ビュー・ルーチン・イベントの本体も同じ。警告を出すか、書き換えるかを決める。

## B-155 [todo|P3] DuckDB 向けの出力（`--target duckdb`）を実装する
- 依存: B-075
- 概要: B-072 の調査（設計書 11 節）で、`--target postgres` の出力は DuckDB 2.0.0 に通らず、`bytea`（`'\x00FF41'`）が黙って別のバイト列になる。`--target sqlite` も 4 点で通らない。PostgreSQL 向けの writer を基に、DuckDB 向けの writer を足すかを、B-075（CSV / Parquet）の結果を見て決める。足す場合の変更点は設計書の方針（案）の (a)〜(d)。

## B-156 [todo|P3] ClickHouse 向けの出力（`--target clickhouse`）を実装する
- 依存: B-075
- 概要: B-073 の調査（設計書 11 節）で、`--target mysql` の出力は、型を直し、`0x...` を `unhex('...')` にすれば ClickHouse に入り、値も一致した。ただし ClickHouse は、範囲を超えた整数（`Int64` に `18446744073709551615` で `-1`）、`Bool` の `2`、ゼロ日付、`\Z` を、エラーにせず別の値にする。専用の writer を足すかを、B-075（CSV / Parquet）の結果を見て決める。足す場合の変更点は設計書の方針（案）の (a)〜(d)。

## B-157 [todo|P3] Cloudflare D1 に復元できる出力（`--target d1`）を設計する
- 依存: B-076
- 概要: B-076 の調査（設計書 11 節）で、`--target sqlite` の出力は libSQL にはそのまま通ったが、ローカルの `wrangler` の D1 には、`BEGIN` / `COMMIT` の拒否と、外部キーの常時検査（`PRAGMA foreign_keys=OFF` が効かない）で、そのままでは通らなかった。スキーマとデータを 1 つのファイルにつなぎ、`BEGIN` / `COMMIT` / `PRAGMA foreign_keys` を除き、先頭に `PRAGMA defer_foreign_keys=on` を足せば、全行が一致した。これを出力の形として持つかを決める。決める前に、実サービスの D1 の制限（1 文の長さの上限、`wrangler d1 execute --file` の大きさの上限）を確かめる。
- 受け入れ条件:
  - [ ] 実サービスの D1（`--remote`）か、Cloudflare のドキュメントで、1 文の長さ・ファイルの大きさの上限を確かめて記録する
  - [ ] `--target` の別の名前にするか、`sqlite` のオプションにするかと、大きい表の分け方を設計書に書く

## B-158 [todo|P3] MySQL 5.5.3 以降に対応する
- 依存: B-080
- 概要: B-080 の調査結果（設計書 11 節）に基づき、`dialectFor` の拒否を 5.5 まで緩め、5.5 は 5.7 向けの `dialect`（`mysql57`）をそのまま使う（B-095 と同じ形）。`dialect` の中身は変えない。確認した版は 5.5.62 だけで、5.5.3 より前は `utf8mb4` がなく実機もないので、対応せず拒否のままにする。5.5.62 は TLS 1.0 までなので、暗号化してつなぐ手段は B-082 の結論による。
- 受け入れ条件:
  - [ ] `dialectFor` が 5.5.3 以降の 5.5 を `mysql57` にし、5.5.3 より前と 5.4 以前は拒否のまま。拒否のメッセージを版に合わせる。`dialect` 以外のコードにバージョン固有の分岐を入れない
  - [ ] 5.5.62 の実機で統合テストが通る（`mysql:5.5`、`--platform linux/amd64`、`--ssl-mode disabled` の専用タスク。`task test:integration` の既定には含めない）
  - [ ] 5.5 の出力（`--target mysql`）を新しい 8.4 と MariaDB に復元して、行数と値が一致する往復テストがある（ゼロ日付、暗黙の `TIMESTAMP` の既定値、日本語を含む）
  - [ ] README の対象バージョンと、5.5 の注意（確認した版が 5.5.62 だけであること、TLS を使えず平文になること、`--ssl-mode preferred` と `required` は `unexpected EOF` で失敗すること）、「Compatibility」の表を更新する

## B-159 [todo|P3] `--tls-min-version` と `--tls-legacy-ciphers` を足して、古いサーバーに TLS でつなげるようにする
- 依存: B-082
- 概要: 設計書 18 節（B-082）の案どおり、TLS の下限（既定 1.2）を下げる `--tls-min-version` と、RSA 鍵交換のスイートを足す `--tls-legacy-ciphers`（既定は偽）を足す。`GODEBUG` に頼らず、5.5.62 と 5.7.21 と 5.7.44 に TLS でつなげる。
- 受け入れ条件:
  - [ ] 2 つのフラグを `tls.go` の 4 か所に反映し、`--ssl-mode disabled` と、Unix ソケットの `preferred` との組み合わせを起動時に拒否する（単体テスト）
  - [ ] 既定のままのときの挙動が今と変わらない（単体テスト）。どちらかが既定から変わったとき、`slog.Warn` を 1 回出す。ハンドシェイクの失敗のヒントを足す
  - [ ] 5.5.62、5.7.21、5.7.44 の実機で、`GODEBUG` なしで TLS の上のダンプが通る（専用タスクの統合テスト。`verify-ca` も含める）
  - [ ] README（フラグの表、TLS の節の警告、5.7 の `GODEBUG` の注意）と「Compatibility」の表を更新する

## B-160 [todo|P3] `--compress gzip` で各出力ファイルを `*.sql.gz` にする
- 依存: B-085
- 概要: 設計書 19 節（B-085）の案どおり、`--compress gzip` で各出力ファイルを gzip にして末尾に `.gz` を付ける（出力はディレクトリのまま。`docker-entrypoint-initdb.d` にそのまま置ける）。`IsOwned` を `.sql.gz` にも効かせ、`--compress` を切り替えても古い形式のファイルが残らないようにする。展開した内容は `--compress none` の出力とバイト単位で一致させ、圧縮後のバイト列の保証は同じ Go の版の範囲とする（19.4 の案 A）。
- 受け入れ条件:
  - [ ] 書き込みの後に gzip を閉じてから sync と commit を行い、失敗時に途切れた `.sql.gz` が最終の名前に出ない（単体テスト）
  - [ ] 展開した内容が `--compress none` とバイト単位で一致し、同じバイナリで 2 回作った圧縮後の出力も一致する。`--compress` を切り替えた再実行で、前回の別形式のファイルが消える
  - [ ] MySQL 8.4 と MariaDB に `*.sql.gz` を復元して、行数と値が一致する（統合テスト）
  - [ ] README（フラグ、決定性の保証の範囲、`IsOwned` の変更、`--commit` との併用不可）を更新する

## B-161 [todo|P3] `--archive tar` で出力を 1 つの tar にまとめる
- 依存: B-085
- 概要: 設計書 19 節（B-085）の案どおり、`--archive tar` で出力を 1 つの tar にまとめる（`-o` はそのファイルのパス）。表ごとのファイルを一時ファイルに書き、commit のときに名前の順で tar にして、1 回の `rename` で置き換える。一時ファイルの掃除とロックは、アーカイブごとに分ける（共用の置き場で他の実行の一時ファイルを消さない）。
- 受け入れ条件:
  - [ ] 名前の順、`ModTime`、`Uid` / `Gid`、`Uname` / `Gname`、`Mode`、`Format` を固定し、同じバイナリで 2 回作った tar が一致する。展開した内容が通常の出力と一致する（単体テスト）
  - [ ] 失敗と `SIGINT` / `SIGTERM` のとき、前回の tar が完全なまま残る。`-o` がディレクトリのとき、または `--archive` なしで通常のファイルのときは、何も読む前にエラーにする
  - [ ] 一時ファイルの掃除とロックがアーカイブごとで、同じ置き場の別のアーカイブの実行を妨げない
  - [ ] README（フラグ、「Failure handling」、`/docker-entrypoint-initdb.d` に tar を置かない注意）を更新する

## B-162 [todo|P3] トリガー・ルーチン・イベントの本体にある `mysql` クライアントのコマンド（`\!` など）を、出力時に拒否する
- 依存: B-086
- 概要: B-086 の確認で、本体の行の途中や継続行の行頭にある `\!` が、復元時に `mysql` クライアントのシェル実行として動くと分かった（先頭のサンドボックス行は、8.0 / 8.4 / 5.7 のクライアントに効かない）。今の検査は `DELIMITER` で始まる行だけ。引用符とコメントの外の `\` コマンドを `writeDelimited` の経路で拒否するか、復元側の設定（`--system-command=OFF`）を README で求めるかを決める。設計書 11 節。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-163 [todo|P3] PostgreSQL 向けの出力で、63 バイトを超える名前のテーブルを読むビューを、短縮後の名前で出力する
- 依存: B-098
- 概要: B-098 でテーブル名は SQL の中で短縮されるが、`pgDialect.ident`（`internal/writer/postgresview.go`）は 63 バイトを超える識別子を一律に拒否するので、そのテーブルを読むビューは「the name ... is over PostgreSQL's limit」の警告つきで出力されない。ビューの中のテーブル名を `pgShortName` で短縮後の名前に書き換えて出力する。B-098 のコードレビューで出た範囲外の指摘。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-164 [todo|P3] PostgreSQL 向けの出力で、63 バイトを超える名前の列を読むビューを、短縮後の名前で出力する
- 依存: B-099
- 概要: B-099 で列名は SQL の中で短縮されるが、`pgDialect.ident`（`internal/writer/postgresview.go`）は 63 バイトを超える識別子を一律に拒否するので、その列を読むビューは警告つきで出力されない。ビューの中の列名を `pgShortName` で短縮後の名前に書き換えて出力する。B-099 のコードレビューで出た範囲外の指摘。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-173 [todo|P3] マスク: 数値と日付を決定的にずらす変換
- 依存: B-166
- 概要: 数値は ±n% のノイズ、日付は決定的なオフセットで、分布は近いまま実値を隠す。同じ元の値は同じ値になる。日付のずらしは `by: <列>` で、同じ利用者などの日付を同じだけずらせる（登録・注文・解約の間隔を保つため）。UNIQUE の列には使えない（B-168 の検出に任せる）。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-174 [todo|P3] マスク: 値の一部だけを残す変換（下 4 桁、メールのドメインなど）
- 依存: B-167
- 概要: カード番号の下 4 桁やメールアドレスのドメインを残し、残りを B-167 の方式で置き換える。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-175 [todo|P3] マスク: 出力にマスク済みであることを示す目印を入れる
- 依存: B-166
- 概要: マスクして出力したファイルに、マスク済みであることと、ルールファイルのハッシュと salt の指紋（`HMAC(salt, 固定文字列)` の先頭数バイト。salt そのものは含めない）を示すコメントを入れ、本番の生データとの取り違えを防ぐ。出力先に前回のダンプがあり、指紋が違うときは、全行が変わる旨を警告する。決定性は保つ。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-182 [todo|P3] スキャン: 決定的なサンプリング（件数または割合の指定）
- 依存: B-177
- 概要: 本番と同じ量の表を全件読むと時間がかかるので、各表から決定的に一部の行だけを読めるようにする。サンプリングでは珍しい値を見逃す旨を README に書き、全件スキャンも選べる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-183 [todo|P3] スキャン: 検出結果からマスクのルールファイルの下書きを出す（`--suggest`）
- 依存: B-177, B-165
- 概要: 検出した列・JSON パスから、B-165 の形式のルールファイルの下書きを出力する。変換は検出したルールの種類から仮に選び、人が直して完成させる。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-186 [todo|P3] スキャン: テスト用でないホストの URL を検出する組み込みルール
- 依存: B-176
- 概要: 設定表に残った Webhook・S3・決済 API などの本番の URL を、テスト環境が叩かないよう検出する。許可するホスト（テスト用のもの）は利用者が設定で指定する。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-189 [todo|P3] マスク: BLOB を同じバイト長の決定的なバイト列にする
- 依存: B-166
- 概要: BLOB・BINARY の中身を捨て、同じバイト長で、salt と元の値から決まるバイト列に置き換える。行サイズと I/O の量を保つ。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

## B-190 [todo|P3] マスク: 文字列の並び順を保つ変換（オプション）
- 依存: B-167
- 概要: ハッシュ化で崩れる `ORDER BY`・範囲検索・`LIKE 'abc%'` の性能の違いを避けたい利用者向けに、並び順を保つ変換を選べるようにする。先頭 n 文字を残す案は情報が漏れるので、方式と README に書くトレードオフを仕様で決める。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）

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

## B-234 [todo|P2] `--target mysql` で、往復できない値を文字集合つきの 16 進リテラルで出力する
- 依存: B-233
- 概要: B-118 の救済の 2 つ目。B-233 で生のバイト列を持つ値は、`_cp932 X'8540'` のように文字集合つきの 16 進リテラルで書く。ほかの値と行は今までどおり。ログに表・列・件数を出す。復元で元のバイト列に戻ることを実機で確かめる（設計書 11 節の確認と同じ形）。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。ログの文言、`INSERT` の区切り（内容ハッシュ）への影響、README の該当節の更新範囲を決める
  - [ ] ダンプを復元した表が、元の表と `CAST(col AS BINARY)` で一致する（`task test:integration` の MySQL 8.0 / 8.4）。割り当てのある値と本物の `?` の行は、今までと同じ出力
  - [ ] README の出力の形式の節を更新する

## B-235 [todo|P2] `--target sqlite` / `postgres` で、往復できない値をエラーにし、置き換えを指定できるようにする
- 依存: B-233
- 概要: B-118 の救済の 3 つ目。文字集合つきのリテラルを書けない `--target sqlite` / `postgres` は、B-233 で生のバイト列を持つ値を見つけたら、表・列・行のキーを示してエラーで止まる（`?` にして続けない）。利用者が明示する指定で、`?`（または `U+FFFD`）に置き換えて続けられる。置き換えた件数は警告に出す。
- 受け入れ条件:
  - [ ] 仕様を確定する（`refine-backlog`）。指定の名前、置き換える文字、エラーの文言を決める
  - [ ] 既定はエラーになり、出力先に触る前に止まる。指定すると置き換えて続き、件数が警告に出る（単体テストと、`task test:integration:postgres`）
  - [ ] README の「Failure handling」節と、フラグの表を更新する

## B-236 [todo|P3] `mysqldance check` に、文字集合に割り当てのない符号の検出（C17）を足す
- 依存: B-124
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
## B-138 [done|P2] 同じ出力先への並行実行を、出力ディレクトリのロックで拒否する
## B-139 [done|P2] リポジトリに LICENSE を置く
## B-140 [done|P2] 本物の `mysql` クライアントで復元する統合テストを足す
## B-144 [done|P2] 長い文字列キーの `ORDER BY` が `max_sort_length` で切れないよう、セッションで最大に固定する
## B-146 [done|P3] コメントの言い過ぎと、台帳の根拠が弱い項目を直す
## B-151 [done|P2] MariaDB 10.11 / 11.4 の統合テストで失敗する 6 件の原因を調べる
## B-152 [done|P2] MariaDB で DB 名つきで作ったトリガーの出力から DB 名を取り除く
## B-153 [done|P2] MariaDB の統合テストの前提を MariaDB に合わせて直す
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
