# Backlog

## B-126 [ready|P3] `--latin1-as-utf8` で指定した列をバイト列のまま読んで書く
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
  - [ ] 14.2 の表（id 1 から 8）を入れた DB の統合テストで、`--target sqlite` と `postgres` の出力に、指定した列の値が UTF-8 の文字として出る（`postgres` は `task test:integration:postgres`）
  - [ ] 不正な UTF-8 の値は、表・列・行のキーを示すエラー（値は含まない）になり、出力先は変わらない
  - [ ] `--target mysql` と組み合わせるとエラーになり、出力先に触らない
  - [ ] 出力が決定的で、並び順と `INSERT` の区切りの扱いが 14.6 のとおりである（指定しない実行の出力は変わらない）
  - [ ] README にフラグと、サーバー側の直し方の表（14.2）を書き、ヘルプにフラグが出る

## B-127 [todo|P3] `--latin1-as-utf8` で `--target mysql` のスキーマを `utf8mb4` に書き換える
- 依存: B-126
- 概要: 設計書 14.7 の 3。値を UTF-8 として書くなら、列の宣言も `utf8mb4` にしないと復元で `?` に化ける（14 節の結果）。指定した列の文字セットと照合順序を 14.5 の対応表で書き換える。
- 受け入れ条件:
  - [ ] 指定した列の宣言が、14.5 の対応表のとおりに書き換わる
  - [ ] `DEFAULT` / `COMMENT` / `ENUM` に非 ASCII がある列は、14.5 のとおりエラーになる
  - [ ] 8.4 の統合テストで、ダンプして復元した値が正しい文字になる
  - [ ] B-126 が入れた「`--target mysql` との組み合わせはエラー」を外す
  - [ ] README を更新する

## B-128 [todo|P3] `mysqldance check` に `latin1` の列の UTF-8 の検出（C12）を足す
- 依存: B-245, B-126
- 概要: 設計書 13.9 の 5、14.7 の 4。`latin1` の列で非 ASCII を含むものを、14.4 の集計問い合わせで 4 つに分類して報告し、`--latin1-as-utf8` を推奨する。
- 受け入れ条件:
  - [ ] 14.4 の 4 つの分類が、13.4 の C12 の重大度で報告される
  - [ ] 非 ASCII のない列は何も出さない
  - [ ] `--no-scan`（B-248）があれば、それに従って省かれる。無ければ常に実行する
  - [ ] README の `check` の節を更新する

## B-131 [ready|P3] 差分の要約を `dump.Run` に組み込む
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
  - [ ] 要約を求めた実行で、単位ごとの状態（added / removed / changed / unchanged）と行数が返り、並びが設計書 15.2 のとおりで `--jobs` によらない
  - [ ] 比較が失敗すると、前回のダンプが残り、一時ファイルが消え、コールバックは呼ばれない
  - [ ] 要約を求めない実行は、前回のファイルを読まず、出力も所要時間も変わらない
  - [ ] 結果は commit が成功した後にだけ渡される
  - [ ] 初回（出力ディレクトリが無い・空）は全部が `added` になり、`--rows-per-file` で部品の数だけが変わったテーブルは、`changed`（追加 0・削除 0、前後のファイル数が違う）になる（設計書 15.2 の単位の考え方）

## B-132 [todo|P3] `--summary` と `--summary-format` を足す
- 依存: B-131
- 概要: 設計書 15.7 の 4。`--summary`（既定は出さない）で、人が読む表を標準出力に出す。`--summary-format json` で JSON Lines にする（15.3、15.5）。終了コードは変えない。
- 受け入れ条件:
  - [ ] `--summary` で 15.3 の表が標準出力に出て、`--summary-format json` で JSON Lines になる。不正な値は使い方のエラー
  - [ ] 失敗した実行では要約が出ない
  - [ ] 付けない実行では、標準出力に何も出ない
  - [ ] README の使い方と「Failure handling」を更新し、`--version` 以外で標準出力を使うことを書く

## B-142 [ready|P3] PostgreSQL 向けの接頭辞インデックスの出力方法を調べる
- 概要: 却下した指摘 R-060 の見直し。`--target postgres` は接頭辞インデックス（`KEY(body(100))`）を列全体のインデックスにして警告する。MySQL は TEXT / BLOB のインデックスに接頭辞が必須なので、該当するインデックスは珍しくない。インデックスはスキーマファイル（データより前）で作るので、btree の行サイズの上限を超える値の `INSERT` で復元が止まると思われる（未再現）。また `UNIQUE KEY(col(100))` は先頭 100 文字の一意性で、列全体の UNIQUE とは制約の意味が違う。実機で確かめ、出力の案（`left(col, n)` の式インデックス、TEXT / BLOB のときは警告して落とす、今のまま）を比べて設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 仕様:
  - 前提: 調べる環境は Docker（`docker version` で確かめ済み）の `postgres:17` と、`task test:integration` と同じ MySQL 8.4。コードは変えない。測定用のスクリプトと SQL は、再現できるように設計書 11 節に載せる（リポジトリには入れない）。
  - 前提: 今の出力は、`internal/writer/postgres.go` の接頭辞インデックスの扱い（警告して列全体のインデックスにする）で確かめる。着手時に `rg 'prefix' internal/writer/postgres*.go` で場所を確かめる。
  - 前提: 値の大きさは、圧縮が効く値（`repeat('a', n)`）と効かない値（乱数の 16 進）の両方を、数百バイトから数 MB まで段階を踏んで入れ、失敗した最小の大きさと、エラーの文言を記録する。TEXT は `utf8mb4`、BLOB 側は PostgreSQL の `bytea` の出力で確かめる。
  - 前提: UNIQUE の比較は、MySQL（`KEY(col(100))` の `UNIQUE`）が、先頭 100 文字が同じ 2 行を拒否し、PostgreSQL の列全体の UNIQUE が受け付ける、という向きを確かめる。逆の向き（MySQL が通し、PostgreSQL が拒む）が起きるかも確かめる。
  - 前提: 式インデックスの案は `left(col, n)`（文字数）と、`bytea` の `substring(col from 1 for n)`（バイト数）。MySQL の接頭辞の長さが、文字列型では文字数、バイナリ型ではバイト数であることを踏まえる。復元（`psql`）できることと、`UNIQUE` を式インデックスで作れること（制約ではなく `CREATE UNIQUE INDEX`）を確かめる。
  - 前提: SQLite 向け（B-036）は、インデックスの大きさに上限がないので影響しない見込み。実機で確かめて設計書に書く。
- 受け入れ条件:
  - [ ] PostgreSQL 17 で、接頭辞インデックスのある TEXT 列に長い値（圧縮が効く値と効かない値）を入れた DB を今の出力で復元し、どの大きさから失敗するかを記録する
  - [ ] UNIQUE の接頭辞インデックスで、MySQL が拒否して PostgreSQL が受け付ける行（またはその逆）があるかを確かめる
  - [ ] 式インデックスの案で、文字数とバイト数の違い（文字列型とバイナリ型）と、復元できることを確かめる
  - [ ] 案の比較と採る方針を設計書 11 節に書く。SQLite 向けの同じ扱い（B-036）に影響するかも書く

## B-143 [ready|P3] 却下した指摘の台帳の ID の重複と古い理由を直す
- 概要: `docs/review-decisions.md` で、R-103・R-104・R-105・R-188 がそれぞれ 2 つの項目に使われている（R-160 は欠番）。コードのコメントは `R-NNN` で台帳を参照するので、どちらを指すか分からない。後から入った側を最大 ID + 1 から採番し直し、コードと文書の参照を付け直す。あわせて、理由が古くなった R-152（「SQLite と PostgreSQL のライタはビューを出力しない」は B-062 / B-064 で成り立たない。別の DB を読むビューは `internal/writer/sqliteview.go` の `writeViews` が理由つきで落とす）と、それを引く `internal/writer/mysql.go` のコメントを今の挙動に合わせる。挙動は変えない。
- 仕様:
  - 決定: 重複のうち「後から入った側」は、見出しの文言を `git log -S'<見出し>' -- docs/review-decisions.md` で調べて決める（B-069 が足した `sqlite3` コマンドのテストの `R-103`・`R-104`・`R-105` は 2026-11-12 で、B-059 の FLOAT の 3 項目（2026-11-11）より後）。`R-188` は `rg -n '^## R-188 ' docs/review-decisions.md` の 2 つ（`writeSQLiteViews` の存在確認と、SQLite の外部キーの親の判定）で同様に決める。採番し直した項目は、着手時点の最大 ID（今は R-279）の次から、台帳の並びの順に振る。
  - 前提: 参照の洗い出しは `rg -n 'R-(103|104|105|188)\b'` を台帳・`docs/backlog-done.md`・`docs/superpowers/`・`README.md`・コードの全部に対して行う。着手時点でコードの参照は `internal/writer/sqlite.go` の `(review ledger R-188, R-228)` の 1 か所（外部キーの親の「完全一致」の話なので、`SQLite の外部キーの親の判定` の項目を指す）。ほかに台帳の中の相互参照があれば付け直す。判断に迷う参照は、周りの文脈で、どちらの項目の話かを決める。
  - 前提: 台帳の ID の初出に PR 番号を書かない（`B-NNN` のみ。メモリの feedback）。
  - 前提: R-152 の理由は、`internal/writer/sqliteview.go` の `writeViews` が、別の DB を読むビューを理由つきで落とすことと、SQLite / PostgreSQL がビューを出力する（B-062 / B-064）ことを書く。`internal/writer/mysql.go` の 72〜73 行目付近のコメント（「The SQLite and PostgreSQL writers output no views at all (R-152)」）は、今の挙動に直す。コメントを信用せず、`writeViews` と PostgreSQL 側の同じ処理を読んで確かめてから書く。
  - 前提: 確認は `task check`（コメントだけの変更で、出力とテストは変わらない）。
- 受け入れ条件:
  - [ ] 台帳の `R-NNN` が全て一意になる。欠番は再利用しない
  - [ ] コード・設計書・`BACKLOG.md` の `R-NNN` の参照が、採番し直した後の正しい項目を指す
  - [ ] R-152 と `internal/writer/mysql.go` のコメントが、今の挙動を説明している
  - [ ] 出力とテストは変わらない

## B-145 [ready|P3] 読み出しの失敗後に `rows.Close()` が残りを読み捨てる時間とロックの保持を測る
- 概要: 却下した指摘 R-084 の見直し。`EachRow` は失敗で戻るときに `rows.Close()` が結果の残りを読み捨て、それが終わるまで `eachTable` は他の読み出しを取り消さない。グローバル読み取りロック（非 InnoDB のテーブルがあるとき、または `--jobs` が 2 以上のとき）を持つ間、書き込みエラーや値のエラーの後も、残りの全走査が終わるまでソース側の書き込みが止まる。Ctrl-C は ctx の取り消しで接続が切れるので当たらない。R-084 の「100 万行は数秒」は小さいデータの見積もりで、測っていない。読んだ範囲で `dump` は失敗後に `Snapshot` を再利用せず、「同じ接続が使える」性質を使うのは `TestEachRowStopsOnCallbackError` だけ。大きいテーブルで測り、案（失敗時に接続を捨てる、読み出しだけ取り消す、今のまま）を比べて設計書に書く。コードは変えない。実装は、結果を見てから別項目にする。
- 仕様:
  - 前提: 測る環境は Docker（`docker version` で確かめ済み）の MySQL 8.4 と、`dump.Run` を呼ぶ、リポジトリに入れない測定用のテスト（`Options.Writer` を包んで、N 行目の `Write` で失敗を返す）。コードは変えない。測定の手順は設計書に書く。
  - 前提: 失敗の注入の位置は、全体の 10% と 90% の 2 通り。ロックの保持は、別の接続から `INSERT` を流して、ダンプの失敗から戻るまで、その `INSERT` が待たされる（`FLUSH TABLES WITH READ LOCK` が保たれる）時間で測る。測る条件は、非 InnoDB の表を 1 つ足した場合（`--jobs 1`）と、`--jobs 2` 以上の場合の 2 つ。
  - 前提: 数千万行は 3,000 万行（InnoDB、主キーあり、1 行 100 バイト前後）を目安にする。ディスクの空きが足りないときは、行数を減らして書き、その行数を設計書に明記する。受け入れ条件の「数千万行」を満たせないなら、満たせなかったと書く。
  - 前提: 経路の調査は `internal/dump/dump.go` の `writeTable` / `writeTables` / `eachTable`、`internal/source/` の `EachRow` と `Snapshot.Close` を読み、失敗した `EachRow` の後に、同じ `Snapshot`（`snap` と `snap.Readers()`）で読み出しや `SHOW` を続ける経路があるかを、`rg` と読みで確かめる。コメントを信用せず、実際の呼び出しを確かめる。
  - 前提: 案は 3 つ（失敗時に接続を捨てる、読み出しだけ取り消す、今のまま）。結果を設計書の読み出しの節に書き、`docs/review-decisions.md` の R-084 に、測った値と採る方針を書き足す（新しい項目にしない。初出の書き方に倣い、PR 番号は書かない）。
- 受け入れ条件:
  - [ ] 数千万行のテーブルで、書き込みの失敗を注入してから `dump.Run` が戻るまでの時間と、その間ロックが保たれることを記録する
  - [ ] `dump` に、失敗した `EachRow` の後で同じ `Snapshot` を使う経路があるかを調べて書く
  - [ ] 案の比較と採る方針を設計書に書き、R-084 を見直す

## B-147 [ready|P3] `--target sqlite` で CHECK 制約を出力する
- 概要: 今は CHECK 制約を出さず、制約ごとに警告している。ビューの許可リスト（`--target sqlite` の節）と同じ方式で式を検査し、通る式の制約を `CREATE TABLE` の中に `CONSTRAINT 名 CHECK (式)` で出す。通らない式（MySQL 固有の関数など）は、今の警告のままにする。結果が MySQL と変わりうる式（文字列の比較など）には、ビューと同様に警告を付ける。
- 仕様:
  - 決定: 式は `information_schema.CHECK_CONSTRAINTS.CHECK_CLAUSE` から読む（MySQL 8.0.16 以降と MariaDB 10.2 以降。5.7 / 5.6 には CHECK がない）。MySQL は列に書いた CHECK もテーブルの CHECK も同じ形で返すので、出力は全部テーブルの制約 `CONSTRAINT 名 CHECK (式)` にする（1 列だけを見る制約なら意味は同じ）。`TABLE_CONSTRAINTS.ENFORCED = 'NO'`（`NOT ENFORCED`）の制約は出さず、理由つきで警告する。
  - 決定: 式の検査と変換は、ビューの許可リストの字句解析（`internal/writer/sqliteview.go` の `lexView` と `viewConv`）を使い回す。式だけを渡せる口を足すか、`SELECT <式>` に包んで通して式の部分を取り出すかは実装で決める。許可リストを通らない式は出さず、「CHECK constraint X is not output: <理由>」の形で警告する（今の警告の文言を理由つきにする）。MySQL と結果が変わりうる式は出したうえで、ビューと同じ形の注意（`caution`）を警告に付ける。
  - 前提: 今の読み出しは `internal/source/dialect.go` の `defChecks`（`TABLE_NAME, CONSTRAINT_NAME`）と `internal/source/def.go` の `defChecks` で、`TableDef.Checks` は名前だけ。式と `ENFORCED` を載せる形に広げる（名前の昇順は保つ）。MariaDB は `ENFORCED` の欄が無いので、方言ごとの問い合わせにする。`--target mysql` の出力は変えない。
  - 前提: 書く場所は `internal/writer/sqlite.go` の `for _, c := range def.Checks`（今は警告だけ）の近くと、`CREATE TABLE` を組む所。制約名は `sqlvalue.QuoteIdent` で引用し、SQLite の制約名の衝突（同じ表の中）はエラーにする。
  - 前提: 統合テストは `task test:integration`（MySQL 8.0 / 8.4）と `task test:integration:mariadb`。出力を `sqlite3`（既存の `compareSQLiteRows` と同じ流れ）で読み込み、制約に反する `INSERT` が失敗することを確かめる。5.7 / 5.6 は CHECK がないので、出力が変わらないことだけを確かめる。
- 受け入れ条件:
  - [ ] 許可リストを通る式の CHECK 制約（列とテーブルの両方）が `CREATE TABLE` に出る
  - [ ] 許可リストを通らない式は出さず、理由を警告に書く
  - [ ] MySQL 8.0 と MariaDB の出力を SQLite で読み込み、制約に反する行の挿入が失敗する統合テストがある
  - [ ] README の SQLite の節（出力しないものの一覧を含む）を更新する

## B-148 [ready|P3] `--target postgres` で CHECK 制約を出力する
- 依存: B-147
- 概要: 今は CHECK 制約を出さず、制約ごとに警告している。ビューの許可リスト（`--target postgres` の節）と同じ方式で式を検査し、通る式の制約を `<db>.90-constraints.sql` に `ALTER TABLE ... ADD CONSTRAINT 名 CHECK (式)` で出す（データの後に張るので、既存の行が制約に合わないと失敗する）。通らない式は今の警告のままにする。`TINYINT(1)` を数値として使う式など、PostgreSQL が拒む形は出さない。
- 仕様:
  - 決定: 式の読み出し（`CHECK_CLAUSE`、`ENFORCED`、`TableDef.Checks` の形）と、列・テーブルを全部テーブルの制約として出す規則は B-147 のとおり。この項目は B-147 の読み出しを使い、PostgreSQL 向けの変換と書き出しだけを足す。`NOT ENFORCED` の制約は出さず警告する。
  - 決定: 式の変換は、ビューの許可リストの PostgreSQL 向け（`internal/writer/sqliteview.go` の `convertView` と `pgViewEnv`）を使い回す。`TINYINT(1)` の列を数値として扱う式（`pgViewEnv` が boolean と整数の混在として拒む形）は、ビューと同じ判定で出さず、理由つきで警告する。
  - 決定: 制約は `ALTER TABLE ... ADD CONSTRAINT 名 CHECK (式)` で、データの後（`<db>.90-constraints.sql`）に出す。既存の行が制約に合わないと復元は失敗する（`NOT VALID` は使わない。黙って通さない）。同じ表の制約名の衝突はエラー。PostgreSQL では制約名が表ごとに一意なので、名前の長さと短縮は外部キーの規則（`internal/writer/postgres.go` の外部キー名の短縮）に揃える。
  - 前提: 書く場所は `internal/writer/postgres.go` の `for _, c := range def.Checks`（今は警告だけ）と、制約ファイルを組む所（`ConstraintWriter` の `WriteConstraints`）。制約ファイルを出す条件（今は外部キーがあるとき）に、CHECK だけの DB も含める。`--rows-per-file` や `--jobs` でファイルが変わらないこと。
  - 前提: 確認は `task test:integration:postgres`（14〜18）。出力を復元し、制約に反する `INSERT` が失敗することと、`pg_constraint` に制約があることを確かめる。MySQL 8.0 / 8.4 と MariaDB の両方で作った DB を入れる。
- 受け入れ条件:
  - [ ] 許可リストを通る式の CHECK 制約が `90-constraints.sql` に出る
  - [ ] 許可リストを通らない式と、PostgreSQL が拒む形は出さず、理由を警告に書く
  - [ ] 制約名が 63 バイトを超えるときは外部キーと同じ規則で短くし、名前の衝突はエラーにする
  - [ ] `task test:integration:postgres`（14〜18）で、出力を読み込み、制約に反する行の挿入が失敗することを確かめる
  - [ ] README の PostgreSQL の節（出力しないものの一覧を含む）を更新する

## B-149 [ready|P3] TiDB を読み出し元にできるようにする（`--jobs 1`）
- 概要: B-070 の調査（設計書 11 節）で、TiDB v8.5.7 は `dialect` を足せば `--target mysql` で読めることが分かった。`tidb` の方言を足し、`pingcap/tidb:v8.5.7` で統合テストを通す。`FLUSH TABLES WITH READ LOCK` が使えないので `--jobs 2` 以上は対象外にし、`@@tidb_snapshot` を使う対応は別項目にする。
- 仕様:
  - 決定: 設計書 11 節の B-070 の「方針（案）」(1)〜(7) のとおりに実装する。要点: `internal/source/dialect.go` の `dialectFor` が `VERSION()` に `TiDB` を含む版（`8.0.11-TiDB-v8.5.7`）を `tidb` にする（`mysql8` より先に判定）。セッション設定から `show_create_table_verbosity` を外す。ビュー依存は `viewDefinitions`、既定値の式の判定は 5.7 の方式。ロックは取らず `START TRANSACTION WITH CONSISTENT SNAPSHOT` だけにする。`--jobs` 2 以上は、`FLUSH TABLES WITH READ LOCK` が使えない理由と `@@tidb_snapshot` が未対応であることを書いたエラーで拒否する。出力の書式の差（`/*T![clustered_index] CLUSTERED */`、`utf8mb4_bin`）はそのまま出す。
  - 決定: ビューの `CREATE VIEW` の解析（列名のリストを持つ TiDB の書式）と、`--target sqlite` / `postgres` でビューが出ない件は、この項目の範囲外（README に、TiDB ではビューが出ない旨を書く）。TiDB が黙って捨てる CHECK・降順・`INVISIBLE` の注意も README に書く。
  - 前提: テストの確認は `pingcap/tidb:v8.5.7` だけ（タグを固定）。`task compat:up NAME=tidb` の仕組み（`Taskfile.yml` の `COMPAT_TIDB_IMAGE`、ポート `33081`）を、`task test:integration:one` に渡す形のタスク `test:integration:tidb` に使う。`test:integration` の既定には含めない。`root` は空パスワード。`task test:integration:mysql57` の定義（`IMAGE` / `VERSION` / `PLATFORM` / `TIMEOUT` / `RESTORE_IMAGE`）に倣い、復元先は `mysql:8.4`。
  - 前提: 統合テストのうち TiDB で意味のないもの（`FLUSH TABLES WITH READ LOCK` を前提にするロックのテスト、`--jobs` 2 以上、CHECK・降順・`INVISIBLE`・`MyISAM` を前提にするテスト）は、`isTiDB` のような判定で理由つきで skip する（`isMySQL57` と同じ形）。
  - 前提: README の Compatibility の表の TiDB の行（今は「MySQL 9.x and other MySQL-compatible servers (TiDB and so on)」に含まれて Unverified）を、テストの結果に合わせて分ける。通ったものだけを「Tested」にする。
- 受け入れ条件:
  - [ ] `dialectFor` が TiDB を判定し、セッション設定・ビュー依存・既定値の式（`CURRENT_TIMESTAMP`）の読み方を設計書の方針どおりにする
  - [ ] `--jobs 2` 以上と、ロックが必要な場合のエラーが、TiDB では理由が分かるメッセージになる
  - [ ] 専用の統合テストのタスク（`task test:integration:tidb`。`test:integration` の既定には含めない）で、ダンプと、MySQL 8.4 への復元・データの一致が通る
  - [ ] README の Compatibility の表と、CHECK・降順・`INVISIBLE` の注意を更新する

## B-150 [ready|P3] CockroachDB を `--target postgres` の復元先として統合テストに入れる
- 概要: B-071 の調査（設計書 11 節）で、`--target postgres` の出力は CockroachDB v26.4.0 に、コードを変えずに復元でき、行数と値が MySQL 8.4 と一致した。手作業の記録を自動テストにし、README の表を「Tested」にできるようにする。`TestPostgres*` のうち、PostgreSQL 固有の確認（後片付けの `DROP DATABASE ... WITH (FORCE)`、`integer` の型名、`pg_constraint.confdeltype`、`pg_constraint` がクラスタ全体を見ること）は、CockroachDB で読み替えるか skip する。
- 仕様:
  - 決定: writer は変えない（設計書 11 節の B-071 の「方針（案）」）。足すのはテスト、`Taskfile.yml` のタスク、README の表だけ。`integer` が 64 ビットになる差は、復元に影響しないので README の Compatibility の注に 1 行書く。
  - 前提: 起動は `task compat:up NAME=cockroach` と同じ（`COMPAT_COCKROACH_IMAGE`、`cockroachdb/cockroach:v26.4.0`、`start-single-node --insecure`、ポート `33082`）。`MYSQLDANCE_TEST_PG_DSN` に `postgres://root@host:port/defaultdb?sslmode=disable` を渡して `go test -run Postgres ./internal/dump` を流す形のタスク `test:integration:cockroach` を足す。MySQL 8.4 は、出力の元を作るために既存の仕組みで起動する。
  - 前提: CockroachDB かどうかは、接続して `SELECT version()` に `CockroachDB` を含むかで判定する（`isCockroach` のような関数。テストの足元の PostgreSQL の判定と同じ場所に置く）。読み替えるのは、後片付けの `DROP DATABASE ... WITH (FORCE)`（`CASCADE` で足りるならそれに）、`information_schema.columns.data_type` の `integer`（`bigint`）、`pg_constraint.confdeltype`（`NULL`）の 3 つ。`pg_constraint` がクラスタ全体を見る件は、後片付けが効けば起きないが、残った DB を拾うテストは、自分の DB の外部キーだけを比べる形に読み替えるか skip する。
  - 前提: 設計書 11 節の B-071 の記録では、`TestPostgresCrossDatabaseOutputDoesNotDependOnTheOrderOfDatabases`、`TestPostgresDeterministicAndMinimalDiff`、`TestPostgresThenMySQLDumpRemovesTheConstraintsFile`、`TestPostgresRefusesValuesItCannotHold`、`TestPostgresBooleanRuleOnThisServer` は、そのまま通り、ほかの 7 つは上の 3 つの理由だけで失敗した。着手時にもう一度流して確かめる。
  - 前提: README の Compatibility の表の CockroachDB の行（今は「Conditional ... no automated test yet (B-150)」）を、テストの結果に合わせて直す。通った確認だけを「Tested」にする。
- 受け入れ条件:
  - [ ] 専用のタスク（`task test:integration:cockroach`。`cockroachdb/cockroach` のタグを固定する。`test:integration` の既定には含めない）で、`TestPostgres*` のうち CockroachDB で意味のあるものが通る
  - [ ] CockroachDB で読み替えた確認と、skip した確認を、テストの中に理由つきで残す
  - [ ] README の Compatibility の表の CockroachDB の行を、テストの結果に合わせる

## B-154 [ready|P3] トリガー・ルーチン・イベントの本体にある DB 名の修飾を警告する
- 依存: B-152
- 概要: B-152 はトリガーの見出しの DB 名だけを取り除く。本体の `INSERT INTO db.log ...` や `db.fn()` は書かれたまま出るので、別の DB 名に復元すると、元の DB を指し続ける。トリガー・ルーチン・イベントの本体に、ダンプ中の DB 名の修飾があれば警告する。書き換えはしない。
- 仕様:
  - 決定: 警告だけ出す。本体は変えない（任意の SQL なので、書き換えは語句解析が要り誤りやすい）。`WARN` を、オブジェクトごとに 1 件（DB・種類（trigger / procedure / function / event）・名前を示し、本体の文は含めない）。別の DB 名で復元する場合に、元の DB を指し続けることをメッセージに書く。
  - 決定: ビューは対象外。`SHOW CREATE VIEW` が、同じ DB の表にも DB 名の修飾を常に付けるので、全ビューに警告が出てしまう。ビューは別の判断が要る（必要が出てから別項目にする）。README にそのことを書く。
  - 前提: 語句の判定は、文字列・コメント・引用符つきの識別子の中を読み飛ばす字句解析で行う。`` `db`.x ``、`db.x`、`` `db`.`x` `` の形で、`db` がダンプ中の DB 名（`lower_case_table_names` が 0 でないときは大文字小文字を区別しない）のものを数える。誤検出（変数名やラベルが DB 名と同じ、など）は、警告の文言に「may」を使い、本体を変えないので害は警告だけ。字句解析は `internal/schemafile`（`triggers.go` の `StripTriggerDB` の近く）に置き、`internal/writer` のビューの `lexView` とは共有しない（別のパッケージで、対象の文法が違う）。
  - 前提: 警告は `internal/schemafile` の `WriteTriggers` / `WriteRoutines` / `WriteEvents` が返せる形にして、`internal/dump` で `logWarning` に載せる（`--jobs` によらず順序が決まること。DB 名、種類、名前の順）。`--target sqlite` / `postgres` はトリガー等を出さない（出力しないものの警告が既にある）ので、`--target mysql` のときだけ。
  - 前提: 5.7 / MariaDB でも同じ字句解析が通ることを、既存の `task test:integration:mariadb` / `mysql57` で確かめる。
- 受け入れ条件:
  - [ ] 本体にダンプ中の DB 名の修飾があるトリガー・プロシージャ・関数・イベントが、DB・種類・名前を示す `WARN` を 1 件出し、本体は出力で変わらない
  - [ ] 文字列・コメントの中の `db.x` と、別の DB の修飾は警告しない（単体テスト）
  - [ ] 警告の順序が `--jobs` と DB の指定順によらず決まる
  - [ ] README の該当節（トリガー等と別の DB 名での復元）を更新し、ビューが対象外であることを書く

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

## B-234 [ready|P2] `--target mysql` で、往復できない値を文字集合つきの 16 進リテラルで出力する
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
  - [ ] ダンプを復元した表が、元の表と `CAST(col AS BINARY)` で一致する（`task test:integration` の MySQL 8.0 / 8.4）。割り当てのある値と本物の `?` の行は、今までと同じ出力
  - [ ] 往復できない値は `_<文字集合> X'..'` で出て、`INFO` のログが DB・表・列・件数を示し、値を含まない。`--jobs` によらず同じ順で出る
  - [ ] 出力が決定的で、キーのない表の並びと `INSERT` の区切りが上のとおりである（単体テスト）
  - [ ] README の出力の形式の節と、「Row order」の記述を更新する

## B-235 [ready|P2] `--target sqlite` / `postgres` で、往復できない値をエラーにし、置き換えを指定できるようにする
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
  - [ ] 既定はエラーになり、表・列・行のキーを示し、出力先は変わらない（単体テストと、`task test:integration:postgres`）
  - [ ] `--replace-unmappable` を付けると `?` で書いて続き、件数が `WARN`（DB・表・列・件数。値を含まない）に出る。`--jobs` によらず同じ順
  - [ ] 原文を持たない行（割り当てのある値、本物の `?`）の出力は変わらない
  - [ ] README の「Failure handling」節と、フラグの表を更新する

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

## B-244 [ready|P2] `--jobs` で、書き出しの警告を表の順に出す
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
  - [ ] `--jobs` が 2 以上で、書き出しの警告が、表の終わる順によらず表の順に出る（単体テスト）
  - [ ] 失敗した実行では、書き出しの警告が出ない（単体テスト）
  - [ ] `jobs_determinism_test.go` が通り、`table dumped` の順序は変わらない
  - [ ] README の「Parallel reads」を更新する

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
## B-129 [done|P3] 差分の要約のための、行の比較の部品を作る
## B-130 [done|P3] 差分の要約のために、前回のファイルを単位に振り分ける
## B-133 [done|P3] `--defaults-file` で接続情報を読めるようにする
## B-134 [done|P3] フラグを DB 名の後ろにも書けるようにする
## B-135 [done|P3] MySQL 9.x の 8.4 との差異を調べる
## B-136 [done|P3] MySQL 向けのデータファイルをトランザクションで包む効果を測る
## B-137 [done|P3] `--jobs` で、大きいテーブルから先に読む
## B-138 [done|P2] 同じ出力先への並行実行を、出力ディレクトリのロックで拒否する
## B-139 [done|P2] リポジトリに LICENSE を置く
## B-140 [done|P2] 本物の `mysql` クライアントで復元する統合テストを足す
## B-141 [done|P3] MySQL 5.7 でも `show_create_table_verbosity` を固定する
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
