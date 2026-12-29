# mysqldance 設計書

日付: 2026-11-09
状態: 承認済み（実装済み: MVP）。2026-11-09 にユーザが承認した。

凡例: 【決定】= ユーザが決めたこと / 【判断】= Claudeの判断（要確認） / 【要確認】= 実装時に実機で確かめること

## 1. 背景と目的

`mysqldump` の extended-insert 出力は、1つの INSERT 文が1行に数万〜数百万文字で並ぶ。1レコード変更しただけでも長大な行全体が差分になり、`git diff` で変更箇所を目で追えない。
`--skip-extended-insert` なら1レコード1行になり差分は綺麗だが、リストアが著しく遅く実用にならない。

**目的**: リストア速度（extended-insert 相当）を保ったまま、1レコード1行で出力し、`git diff` で変更が見えるダンプツール `mysqldance` を作る。

【決定】最終的なビジョンは「mysqldump の代替となる高機能ダンプツール」。ただし MVP は絞る（後述）。
- 最終的に欲しい特性: 高速（並列取得）、バックアップファイルをgit管理して差分が追える、他DBMS（PostgreSQL / SQLite）へデータを移せる。

【決定】mysqldump の出力をフィルタする方式ではなく、MySQL に直接接続する自前ダンパーとして作る。理由は、並列取得・他DBMS出力といった将来拡張をフィルタ方式では載せられないため。
- 整形だけなら簡単だが、自前ダンパーは重い。MVP でその重さを引き受ける範囲は「テーブル＋ビューの出力」に限る。

## 2. ゴール / 非ゴール / アンチゴール

### MVP のゴール
- 小さな DB をダンプし、バックアップファイルを git 管理したとき、`git diff` でレコード単位の変更が綺麗に見える。
- 出力はそのまま `mysql < file.sql` や MySQL 公式 Docker イメージの `/docker-entrypoint-initdb.d/` でリストアでき、速度は mysqldump の extended-insert と同等。

### MVP の非ゴール（将来拡張。構造上の余地だけ残す）
- 並列取得
- PostgreSQL / SQLite 向け出力
- 巨大テーブルの主キー範囲による分割出力
- トリガー、ストアドルーチン、イベント
- 日常運用のバックアップ置き換え（MVPの成功基準は「小さなDBで git diff が綺麗に出る」こと）
- 「前回からの差分だけを取る」増分バックアップ。【決定】差分バックアップとは、出力が決定的で git のテキスト差分・delta が効くことを指す。履歴整理は git 側（shallow clone 等）の仕事でツールは関与しない。

### アンチゴール（技術的に動いても失敗とみなす）
- 同じデータなのに実行のたびに出力が変わり、git に無駄な差分が出る。
- リストアが `--skip-extended-insert` 並みに遅くなる。
- 出力を読み間違えて、データが破損・欠落する（値のエスケープ、型の扱いの誤り）。

## 3. 技術選定

【決定】言語は Go。単一バイナリで配布でき、並列処理が書きやすい。リンタ・ビルドは `gofmt` / `golangci-lint` / `goreleaser` / `go test`、タスクランナーは `task`（ユーザのグローバル開発ルールに従う）。
- MySQL ドライバ、CLI ライブラリ等の具体選定は実装者に任せる。

## 4. 出力仕様

### 4.1 ファイルレイアウト

【決定】出力は1つのフラットなディレクトリ。サブディレクトリは使わない（MySQL 公式イメージの `docker-entrypoint-initdb.d` はサブディレクトリを辿らないため。11 節で確認済み）。ファイル名の辞書順にロードすれば正しく復元できること。複数 DB を同じディレクトリに入れられること。

```
dump/
  mydb.00-schema.sql        # 固定ヘッダーの SET 群 / CREATE DATABASE IF NOT EXISTS / USE / テーブル・ビュー定義
  mydb.10-data.users.sql    # 固定ヘッダー（SET 群 + USE mydb）+ INSERT
  mydb.10-data.orders.sql
```

- 辞書順で「スキーマ → データ」の順になる。
- 各ファイルに `USE <db>` を含めるので単独でも流せ、複数 DB が混ざらない。
- 【判断】ファイル名に使うのは ASCII の英数字と `.` `_` `-` のみ。それ以外を含む DB 名・テーブル名はエスケープ規則を決めて対応する（規則は実装者が決め、README と本書に追記する。ロケールによる辞書順の変動を避けるため）。
  - 【実装】`internal/naming` の規則: DB 名・テーブル名のうち `[A-Za-z0-9_-]` のバイトはそのまま残し、それ以外（`.` `%` 空白、非 ASCII の UTF-8 の各バイトを含む）は 1 バイトずつ `%XX`（大文字の 16 進）にする。例: `my.db` → `my%2Edb`、`日本` → `%E6%97%A5%E6%9C%AC`。区切りの `.` は名前の中に現れないので、`mydb` と `mydb2` のように接頭辞を共有しても並びが崩れない。エスケープ後のファイル名が 255 バイトを超えたらエラー（その DB のファイルは何も書かない）。小文字にすると同じになるファイル名が 1 回の実行の中にあってもエラー。
- 【判断】将来の範囲分割は `mydb.10-data.orders.0001.sql` のように末尾に番号を足す。MVP では作らない。
  - 【実装】`--rows-per-file N`（B-009、既定 0 = 分割しない）で作る。主キー（なければ並べ替えのキー、それも無ければ行全体）のハッシュ（FNV-1a を混ぜたもの）を N で割った余りが 0 の行の後でファイルを閉じる。分割して 2 ファイル以上になったテーブルだけ、`mydb.10-data.orders.0001.sql` のように 4 桁以上のゼロ詰めの番号を付ける（1 ファイルなら従来の名前）。ファイル数が 10000 以上なら、そのテーブルの全ファイルを同じ桁数にそろえる。
- 使い方: `docker run -v ./dump:/docker-entrypoint-initdb.d mysql` で初期化データとしてそのまま使える。

### 4.2 データファイル

【決定】`INSERT INTO t VALUES` の後ろに、1レコード1行で並べる。リストア速度を保つため複数行を1文にまとめる（extended-insert）。

```
INSERT INTO `t` VALUES
(1,'a'),
(2,'b'),
(3,'c');
```

- 【判断】1つの INSERT 文に含める最大レコード数・最大バイト数の上限を設ける（`max_allowed_packet` 超過回避）。上限に達したら新しい INSERT 文を始める。上限値は設定可能にし、デフォルトは実装者が決める。ただし分割位置が実行ごとに変わらないよう、決定的な規則（レコード数ベース等）にすること。
  - 【実装】内容で区切る規則（content-defined chunking）: 各行の出力文字列 `(...)` の FNV-1a 32 ビットハッシュに MurmurHash3 の finalizer（`mix32`）をかけた値を `RowsPerInsert` で割った余りが 0（B-058。生の FNV-1a は下位ビットが入力の下位ビットにしか依存せず、偶数の値で偏った） の行の後で文を閉じる。文の大きさが `MaxInsertBytes` に達した行の後でも閉じる。最後の行の後は必ず閉じる。既定値は `RowsPerInsert` = 1000（平均の行数）、`MaxInsertBytes` = 1048576。区切りが行の内容だけで決まるので、1 行の追加・削除・更新で変わるのはその行の近くだけになる。
- 各ファイルの先頭に固定ヘッダーを付ける（`USE <db>`、`SET FOREIGN_KEY_CHECKS=0`、`SET UNIQUE_CHECKS=0`、文字コード設定など）。ヘッダーは毎回同じ内容なので差分に出ない。

### 4.3 スキーマファイル

- 【実装】ファイル内の順序: 固定ヘッダー（先頭の行は `\C utf8mb4`（B-266）、続いて `SET` 群で `SET NAMES utf8mb4` が先頭）→ `CREATE DATABASE IF NOT EXISTS ...` → `USE <db>` → テーブル → ビュー。`SET NAMES` を `CREATE DATABASE` より先にするのは、クライアントの既定の文字コードが `utf8mb4` でなくても非 ASCII の DB 名を正しく読ませるため。
- `SHOW CREATE TABLE` の結果（外部キー・制約を含む）をそのまま使う。【決定】外部キーはテーブル定義内にインラインで含める。mysqldump と同じ考え方。
- テーブルは名前順に並べる（依存関係順にはしない）。ヘッダーで `FOREIGN_KEY_CHECKS=0` にするので順序は問題にならず、循環参照する外部キーも許容される。
- テーブルを先に、ビューを後に並べる。ビュー同士の依存は依存関係順に並べる必要がある。`information_schema.VIEW_TABLE_USAGE` は MySQL 8.0.13 以降で使える（8.0.46 / 8.4.13 で確認済み。11 節）。使えない環境でのフォールバックは実装者が決める（例: 定義の文字列解析、または制限事項として明記）。
- `AUTO_INCREMENT=N` の現在値は、テーブル定義に含まれると差分の原因になる。【判断】定義からは除き、データから導ける形にするか、方針を決めて README に書く。実装者が決めてよい（要レビュー）。

## 5. 決定的な出力（最重要要件）

同じデータなら必ず同じバイト列になること。

- 【判断】行の並び順:
  1. 主キーがあれば主キー順。
  2. なければ NOT NULL のユニークキー順。
  3. どちらもなければ全列の値でソートして順序を固定する。大きなテーブルで遅くなる場合は警告を出す。
- 出力に、ダンプ時刻・サーバーバージョン・ホスト名など毎回変わる行を含めない。
- 参考: mysqldump はデフォルトで `ORDER BY` を付けず、InnoDB ではクラスタ化インデックス順（主キーがなければ隠し行 ID 順＝ほぼ挿入順）で返る。`OPTIMIZE TABLE`・再構築・レプリカ・リストアし直しで順序が変わりうるため、本ツールは明示的に `ORDER BY` を使う。
- 値の表現（数値、文字列のエスケープ、NULL、日時、BLOB/BINARY は 16 進、BIT、JSON、浮動小数点の表記）は実行ごとに同一でなければならない。【判断】基本は mysqldump の表記に合わせる（BLOB / BINARY / VARBINARY は `0x` + 16 進）。ただし次の 2 点は意図的に mysqldump と異なる【差異あり。どちらも意図的な差異として残す。根拠は 11 節】。(1) `BIT` は mysqldump が 16 進（`0x15`）で出すのに対し、本ツールは `b'10101'` 形式で出す（値が読みやすく、バイナリ文字を含まない）。(2) 空の BLOB は mysqldump が `_binary ''`、本ツールは `''`（本ツールは 16 進かプレーンなリテラルだけを出し、空の値は常に `''` と書くため。復元後は同じ空の BLOB になる）。なお浮動小数点は、`DOUBLE` はテキストプロトコルの文字列のまま出す。`FLOAT` はサーバーが有効数字 6 桁で出して値が変わるので、`` `f` * 1e0 `` で正確な `DOUBLE` として読み、`float32` の最短表記に直して出す。`-0` は整数 `0` の単項マイナスになって符号が落ちるので、`-0e0` と出す【決定。B-059。検証結果は 11 節】。
- 注: `BOOLEAN` は `TINYINT(1)` の別名で、データ部分は `0`/`1` の数値。型の情報は `CREATE TABLE` 側にしか残らない。

## 6. 一貫性

【判断】MVP は1接続で `REPEATABLE READ` + `START TRANSACTION WITH CONSISTENT SNAPSHOT` を使い、全テーブルが同一時点の内容になるようにする。テーブルは順に処理する。
- 【実装】複数 DB も同じ接続・同じトランザクションで読む（`source.Snapshot.Use` で `USE` を切り替える）ので、DB をまたいでも同一時点の内容になる。切り替えるとき、DB ごとのキャッシュ（列カタログ、警告）は捨てる。
- 並列取得では、複数接続を同一スナップショットに揃える。方式は 6.1 で確定し、B-042 で実装した（`--jobs N`、既定 1）。

### 6.1 並列取得の一貫性（B-041 で実機検証済み）

【決定】並列取得は、ロック用の 1 接続と読み出し用の N 接続で構成する。手順は次のとおり。

1. ロック用の接続で `FLUSH TABLES WITH READ LOCK` を実行する。
2. 読み出し用の各接続で `SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ` と `START TRANSACTION WITH CONSISTENT SNAPSHOT` を実行する。ロックを持ったまま、全接続で行う。
3. 全接続のスナップショットが開始したら、**全テーブルが InnoDB なら `UNLOCK TABLES` で直ちに解放する**。**InnoDB 以外のテーブルが 1 つでもあれば、読み書きが終わるまでロックを持ち続ける**（今の単一接続の方式と同じ規則）。

検証した事実（`internal/source/parallel_snapshot_test.go`。MySQL 8.0 と 8.4 の両方で通った）:

- **同一時点になる**: ロックを持っている間は、書き込み側（別接続の `INSERT`）がブロックされるので、100 ms ずつずらして開始した 4 接続のスナップショットが、全て同じ内容を読む。ロックを使わない対照実験では、書き込みが続くと接続ごとに行数が食い違う。
- **ロック中でもスナップショットは開始できる**: `START TRANSACTION WITH CONSISTENT SNAPSHOT` と `SELECT` は、他の接続が持つグローバルな読み取りロックに止められない。
- **ロックを解放した後**: InnoDB のテーブルは、スナップショットが開始済みなので、解放後に書き込まれた行を読まない。MyISAM のテーブルはスナップショットに入らないので、解放後の書き込みが見える（検証では 3 行が 4 行になった）。したがって InnoDB 以外のテーブルがあるときは、ロックを持ち続ける。
- **必要な権限**: `FLUSH TABLES WITH READ LOCK` は `RELOAD` が要る。無いと error 1227 で失敗する。スナップショットの開始と読み出しは `SELECT` だけでよい。`SELECT` と `RELOAD` があれば方式の全体が動く。
- **書き込みを止める時間**: ロックの取得から、全接続のスナップショット開始までの時間。実測では接続 4 本で、接続の間に 100 ms 置いても 約 0.45 秒（間隔の 400 ms を除くと約 40 ms）。ただし `FLUSH TABLES WITH READ LOCK` は、実行中の長い文を待ってから取得される。実測では 2 秒の文に約 1.7 秒待たされた（その間は、後から来た書き込みも止まる）。InnoDB だけなら、止める時間は取得の待ちと接続の数に比例する開始時間だけで、読み出しの長さには依存しない。InnoDB 以外のテーブルがあると、読み出しの全期間になる。
- **InnoDB 以外のテーブルへの影響**: MyISAM などは、ロックを持っている間だけ一貫する。ロックを解放した後は、他の接続の書き込みが見える。このため上の規則（持ち続ける）にした。

【判断】採用しなかった案: `LOCK INSTANCE FOR BACKUP`（8.0 以降）は DDL だけを止め、DML を止めないので、位置を固定できない。ロックなしで各接続が順にスナップショットを開始する方式は、対照実験のとおり食い違う。

【実装】B-042。`source.Open` の `Config.Jobs`（2 以上）が上の手順をそのまま行う。`Snapshot.Readers()` が読み出し接続（先頭は `Snapshot` 自身）を返し、`dump` はテーブルごとに 1 接続を割り当てて、行の読み出し・描画・一時ファイルへの書き出しだけを並列にする。スキーマ・メタデータ・警告は先頭の接続で直列に読むので、出力は並列度によらない。方式から決まる点は次のとおり。
- 2 以上のときは InnoDB だけでも常に `FLUSH TABLES WITH READ LOCK` を使う（接続を揃えるため）。`RELOAD` が要り、無ければ `RELOAD` と `--jobs 1` を挙げたエラーで失敗する。
- `--no-lock` とは併用できない（使い方のエラー）。ロックなしではスナップショットが揃わず、黙って不整合にも、黙って直列にもしない。
- 非 InnoDB の判定は、ロックを取った後に行う（ロックは DDL を止めるので、判定と読み出しの間に競合しない）。
- 既定は 1。今までの経路（ロック用の接続を分けず、InnoDB だけならロックなし）をそのまま通る。
- 失敗や Ctrl-C のときは、読み出しの全接続とロック用の接続を閉じる。複数のテーブルが失敗したときは、失敗したテーブルのどれかのエラーを返す（最初の失敗が他を止めるので、どれかは時間で変わりうる）。止められたことによるキャンセルのエラーは返さない。

注意: 手順 3 で InnoDB だけのときにロックを解放すると、解放後は DDL（`ALTER` や `DROP TABLE`）が走りうる。スナップショットはカタログ（`information_schema`、`SHOW CREATE`）を覆わないので、これは今の単一接続の方式（README 参照）と同じ限界である。ロックを解放する前に、全テーブルのエンジンを確かめる必要がある（今の `source.Open` と同じ規則）。

確かめていないこと: `RELOAD` 以外の権限（8.0 以降の動的権限 `FLUSH_TABLES` など）で `FLUSH TABLES WITH READ LOCK` が通るか、MySQL 5.7 と MariaDB での同じ検証（`FLUSH TABLES WITH READ LOCK` 自体は通る）、レプリカ上での動作、GTID やバイナリログの位置との対応、接続数が数十本のときの開始時間、クラウドのマネージド MySQL（`RELOAD` を付けられないことがある）。

## 7. CLI

- 【判断】`mysqldance` コマンドが接続情報（host / port / user / password / socket）、対象 DB（複数指定可）、出力ディレクトリを受け取る。詳細なフラグ名は実装者が決める。
- 接続情報の受け渡し方法（`--defaults-file`、環境変数等）は mysqldump に倣う。パスワードをコマンドラインに必須にしない。

## 8. 将来拡張のための構造

- 内部では「テーブル定義」「列の型情報」「型付きのレコード値」を構造として持つ。SQL 文字列を直接組み立てるのではなく、レコードの値を構造化したうえで MySQL 向け出力に変換する。これにより PostgreSQL / SQLite 出力（boolean への変換、制約を後付けする順序など）を後から足せる。
- 出力ライタは差し替え可能なインターフェースにする。
- 取得部はテーブル単位で独立に呼び出せるようにして、将来の並列化に備える。
- ファイル名規約に、範囲分割の番号を足せる余地を残す。

## 9. テスト方針（実装者への指針）

- 値の表現（エスケープ、バイナリ、日時、NULL、巨大値）のラウンドトリップ検証: ダンプ → リストア → 元とデータが一致することを実 MySQL で確認する。
- 決定性の検証: 同じ DB を2回ダンプして出力が完全一致する。1レコードを更新したとき、差分が該当する1行だけになる。
- Docker の MySQL 公式イメージに出力ディレクトリをマウントして初期化できる。
- 主キーなしテーブル、複数 DB、外部キーの循環参照、ビューの依存を含む DB を用意する。

## 10. 実装者に任せること

MySQL ドライバ・CLI ライブラリの選定、パッケージ構成、フラグの細部、デフォルトの INSERT 分割上限、ファイル名エスケープ規則、AUTO_INCREMENT の扱い、ビュー依存解決のフォールバック。

## 10.5 レビューで確定した判断（すべて【判断】）

- **ビューの DEFINER**: `DEFINER=...` 句は出力から除く（リストア先にユーザがいなくても通り、ダンプ元のユーザ名が差分に出ないため）。`SQL SECURITY` は元の定義のまま残す。
- **固定ヘッダーのセッション設定**: `sql_mode`（固定値）、`time_zone='+00:00'`、文字コード（`utf8mb4`）、`FOREIGN_KEY_CHECKS=0`、`UNIQUE_CHECKS=0` を明示する。ダンプ側の接続も同じ `time_zone` に揃えて読み出す。`TIMESTAMP` 列の値が実行環境で変わらないようにするため。ダンプ側の接続ではさらに `sql_mode=''`・`sql_quote_show_create=1`・`show_create_table_verbosity=0` をセッションで固定する（mysqldump と同じく `sql_mode` を空にする。サーバー既定の `ANSI_QUOTES` で識別子が `"t"` になったり、`PAD_CHAR_TO_FULL_LENGTH` で `CHAR` の値が埋められたりしないように）。
- **`Rows` の戻り値**: 【実装】`source.Rows` は `[][]sqlvalue.Value` を返す。`Value` は列の型名・サーバーが返したバイト列（コピー）・NULL かどうかを持つ。MySQL 向けのリテラル化は `Value.Literal()` で、`dump` がデータファイルへ渡す直前に呼ぶ。キーのないテーブルの並べ替えキーは、従来どおりリテラルをカンマでつないだ文字列で、出力はバイト単位で変わらない。
- **列単位の権限**: 読めない列があるテーブル（`information_schema.COLUMNS` は権限のある列しか出さないが、`SHOW CREATE TABLE` は全列を出す）は、列を黙って落とさずエラーにする。
- **リストア先**: 空の DB（初期化）が主用途。スキーマファイルは mysqldump と同様に `DROP TABLE IF EXISTS` / `DROP VIEW IF EXISTS` を `CREATE` の前に置く。データファイルに `TRUNCATE` / `DELETE` は付けない。
- **AUTO_INCREMENT**: `CREATE TABLE` から `AUTO_INCREMENT=N` を除き、カウンタの値は復元しない。リストア後は最大値 + 1 から採番される。末尾の行を削除した履歴があると元と採番がずれるが許容し、README に明記する。
- **行の並び順の比較**:
  - 主キー / NOT NULL ユニークキーがあるテーブルは、`ORDER BY` でキー順に取得する。文字列キーは照合順序で順序が変わらないよう、バイナリ比較（`BINARY` 等）で並べる方式を採る。具体的な書き方（インデックスが使えなくなる場合の性能影響を含む）は実装者が決める。
  - NULL 可のユニークキーしかないテーブルは「キーなし」として扱う。
  - キーがないテーブルは、各行を出力する文字列に直し、そのバイト列を Go 側で昇順ソートする（メモリ内ソート）。重複行はそのまま並ぶ。
- **生成列 / 特殊な型**: 生成列は出力から除外する。生成列または `INVISIBLE` 列を持つテーブルは、`INSERT INTO t (col1, col2, ...) VALUES` と列リストを付ける。それ以外は列リストなし。`ENUM` / `SET` / `DECIMAL` / `GEOMETRY` 等の値の表記は mysqldump に合わせる（`GEOMETRY` や `BLOB` は hex）。
- **対象 DB**: 対象 DB は明示指定のみ（`information_schema` / `mysql` / `sys` / `performance_schema` は指定されてもエラー）。InnoDB 以外のストレージエンジンのテーブルが含まれる場合は、一貫性が保証されない旨を警告して続行する。権限が足りずに見えないテーブルがあればエラーにする。
- **ファイル名の接頭辞衝突**: `mydb` と `mydb2` のような DB 名の組み合わせで `.00-schema.sql` / `.10-data.` の並びが崩れないことを、エスケープ規則の設計制約とする（DB 名とそれ以降を区切る `.` を、DB 名内では必ずエスケープする等）。
- **【決定】想定データ規模（MVP）**: 1 DB あたり 10 テーブル程度、最大テーブルで 10 万行程度。この規模なら、主キーなしテーブルのメモリ内ソートや 1 接続の長いトランザクションを許容する。大規模データ向けのストリーム処理は将来拡張。ただし規模を大きく超えたときは警告を出すこと（閾値は実装者が決める）。【実装】推定行数（`TABLE_ROWS`）が 50 万行を超えるテーブルは、キーがないものだけ警告する（全行をメモリに読んで並べ替えるため）。キーのあるテーブルは B-044 で行ストリームになり、警告しない。
- **【決定】対象バージョン（MVP）**: MySQL 8.0 系以降（8.4 を含む）。5.7 系は MVP では対象外。MariaDB は B-038 で対応した（10.11 と 11.4 で確認。バージョンでは拒否しない。`SEQUENCE` / `SYSTEM VERSIONED` はエラー）。将来、古いバージョン（5.7 系等）のデータを持ってきたい意向があるので、バージョン依存の処理（ビュー依存解決、`CREATE TABLE` の出力形式の差など）は 1 か所にまとめて差し替えやすくしておく。テストは 8.0 系と 8.4 系で行う（【判断】）。

## 11. 未確認事項（実機で確かめる）

確認日: 2026-11-09。確認には `mysqldance` 本体（Task 1〜6 の実装）を使った。

- 【確認済み】公式イメージが `docker-entrypoint-initdb.d` のサブディレクトリを辿らず、辞書順で実行すること。
  - 確認したバージョン: `mysql:8.0`（8.0.46）と `mysql:8.4`（8.4.13）。
  - 方法: テスト用 DB（改行・引用符・バックスラッシュ・日本語を含む文字列、BLOB / VARBINARY / BIT、外部キー、依存する 2 段のビュー）を持つ MySQL を起動し、本ツールで出力ディレクトリを作り、新しい（データのない）`mysql` コンテナの `/docker-entrypoint-initdb.d` に渡して初回起動した。
  - 結果（平置き）: エントリポイントのログが `vdb.00-schema.sql` → `vdb.10-data.blobs.sql` → `vdb.10-data.orders.sql` → `vdb.10-data.users.sql` の順に `running` を出し、エラーなしで完了した。テーブル 3 つとビュー 2 つが作られ、全行が入った。行数は元の DB と復元後で一致（`users` 3 / `blobs` 4 / `orders` 2 / ビュー `v_users` 3 / `v_top` 2。両バージョンとも）。さらに `mysqldump --hex-blob --skip-extended-insert` のダンプ同士（元の DB と復元後の DB）の差分なしで確認した（文字列のエスケープ、BLOB、BIT、外部キー、ビューも一致。比較は `--hex-blob` の表記上のもので、空の BLOB は両方 `_binary ''` と出るため、空と NULL の区別は保たれている）。
  - 結果（サブディレクトリ）: 同じファイルを `/docker-entrypoint-initdb.d/dump/` の下に置くと、ログに `[Warn] [Entrypoint]: /usr/local/bin/docker-entrypoint.sh: ignoring /docker-entrypoint-initdb.d/dump` が出て何も実行されず、データベースは作られない。4.1 節の「フラットな 1 ディレクトリ」の前提は正しい。
  - 注: この環境の Docker デーモンは別ホストにあり、ホストのディレクトリのバインドマウント（`-v <dir>:/docker-entrypoint-initdb.d`）ではコンテナ内の `ls -la /docker-entrypoint-initdb.d` が `total 0`（ディレクトリは存在するが中身が空）だった。マウント自体の失敗ではなく、デーモン側からホストのパスが見えないためと考えられる（原因までは調べていない）。そのため `docker create` + `docker cp <dir>/. <container>:/docker-entrypoint-initdb.d/` + `docker start` で渡した。ローカルの Docker なら通常のバインドマウントで同じ結果になるはずだが、バインドマウント自体は今回の環境では未確認。
- 【差異あり】`BIT`・`BLOB` などの mysqldump における表記（8.0.46 / 8.4.13 の `mysqldump` で確認）。5 節の本文を直した。
  - `BLOB` / `VARBINARY`: `--hex-blob` ありなら `0x00FF10` のように `0x` + 16 進で、本ツールと同じ。`--hex-blob` なしだと `_binary '...'`（バイナリがそのまま入る）になる。空の BLOB は `--hex-blob` ありでも `_binary ''`（本ツールは `''`）。
  - `BIT(5)`: 設計時の想定（`b'...'`）と違い、mysqldump は `--hex-blob` ありなら `0x15`、なしなら `_binary '...'` に 0x15 の 1 バイトをそのまま入れて出す。`b'10101'` 形式にはならない。本ツールは `b'10101'`（`b'1'` のように先頭の 0 は省く）で出す。両方とも復元後の値は同じ（`BIN(bits)` で確認）。本ツールの `b'...'` は 16 進より値が読みやすく、バイナリ文字を含まないので意図的な差異として残す。
  - 空の BLOB: mysqldump は `_binary ''`、本ツールは `''`。これも意図的な差異として残す（本ツールは 16 進かプレーンなリテラルだけを出し、空の値は `''` と書く）。復元結果は、本ツールの出力から復元した行で `hex(b)` が空文字列（NULL ではない）になること、および `--hex-blob` のダンプ同士の差分が空であること（両方 `_binary ''`）で確認した。
  - 文字列（`'...'`）の `\n` `\'` `\"` `\\` のエスケープ、NULL は mysqldump と本ツールで一致した。
- 【確認済み】`information_schema.VIEW_TABLE_USAGE` は MySQL 8.0.46 と 8.4.13 の両方で使え、2 段のビュー（`v_top` → `v_users` → `users`）の依存が取れた（`SELECT view_name, table_name FROM information_schema.VIEW_TABLE_USAGE`）。Task 5 の統合テスト（`internal/source` の統合テスト。`task test:integration` で 8.0 と 8.4 の両方を起動して実行）でも同じ 2 バージョンで使われ、通っている（Task 5 のレビュー時の実行結果に基づく。今回は再実行していない）。8.0.13 より前の版は確認していない（対象外）。
- 【差異あり】`FLOAT` / `DOUBLE` のラウンドトリップ（確認日: 2026-11-10。`mysql:8.0` と `mysql:8.4` で確認）。`DOUBLE` は `-0` を除いて一致するが、`FLOAT` は一致しない。`-0` は両方で `0` に戻る。5 節の「浮動小数点の表記」の検証結果。
  - 方法: `internal/dump` の統合テスト `TestFloatDoubleRoundTrip`。`FLOAT` と `DOUBLE` の列を持つ表に、境界値（`0.1`、`1e38`、`3.4028235e38`（FLOAT の最大値）、`1.17549435e-38`（FLOAT の最小の正規化数）、`1.7976931348623157e308`（DOUBLE の最大値）、`2.2250738585072014e-308`、`16777216`、`0.30000000000000004` など）と、`0`・`-0`・サブノーマル数（`1e-40`、`1e-310`、各型の最小の正の値）、固定のシードで作った乱数のビット列（NaN と無限大を除く）を合わせて 300 行入れ、ダンプ → 元の DB を削除 → 復元した。読み出しはバイナリプロトコル（プリペアドステートメント）で行い、IEEE 754 のビット列を比較した。
  - `DOUBLE`: `-0` の 1 行を除く 299 行がビット単位で一致した（両バージョン。サブノーマル数も一致）。テキスト表記は往復に十分な桁数で出ていた（桁数の決め方までは調べていない）。`-0`（`0x8000000000000000`）は `0` になり符号が落ちる（原因は未調査。サーバーの表記かリテラルの扱いかは切り分けていない）。
  - `FLOAT`: 300 行中 279 行が不一致だった（両バージョン。`-0` の 1 行を含む。件数は乱数の生成方法に依存する）。サーバーのテキストプロトコルは `FLOAT` を有効数字 6 桁で出すため、7〜9 桁が必要な値で下位ビットが落ちる。例: 最大値 `3.4028235e38`（`0x7f7fffff`）は `3.40282e+38`（`0x7f7fffee`）、`16777216`（`0x4b800000`）は `1.67772e+07`（`0x4b7ffff0`）、`0.33333334`（`0x3eaaaaab`）は `0.333333`（`0x3eaaaa9f`）として出力され、復元後に値が変わる。`0.1` のような 6 桁で収まる値は一致する。
  - 対応（B-059）: 修正した。`-0` の原因は、サーバーが `-0` と出力し、その `-0` が整数 `0` の単項マイナスとして復元されること（`-0e0` なら符号が残る。8.4 で確認）。`FLOAT` は `` `f` * 1e0 `` で正確な `DOUBLE` として読み（`CAST(f AS DOUBLE)` は 5.7 と 8.0.17 より前で使えない）、`float32` の最短表記で出す。`FLOAT` の最大値は `3.4028235e38` と書くと `DOUBLE` として範囲外になり、サーバーが拒否する（8.4 で確認）ので、その場合は正確な `DOUBLE` の表記にする。以下は B-016 の時点の記録。
  - 対応（B-016、当時）: この項目（B-016）は検証だけを行った。修正は B-059 に積んだ。なお `CAST(f AS DOUBLE)` は `0.1` を `0.10000000149011612` にするので、そのまま使うと表記が変わり読みにくい。有効数字 9 桁で出す方法なども含めて B-059 で決める。テストは既知の不一致（`FLOAT` の 6 桁への丸めと `-0`）だけを許して skip し、それ以外の不一致は失敗にする。出力が正確になれば skip せず通る。
- 【差異あり】MariaDB と MySQL の差異（B-037。確認日: 2026-11-10。`mariadb:10.11`（10.11.19）と `mariadb:11.4`（11.4.13）の 2 つの LTS を、比較用の `mysql:8.4`（8.4.13）と並べて確認した）。12 節の「記憶ベースで未確認」だった差異を実機で確かめた。コードは変えていない。
  - 方法: 同じ SQL（生成列、`INVISIBLE` 列、外部キー、CHECK、降順・接頭辞インデックス、ビュー、JSON 列、式の既定値、シーケンス、システムバージョニング、`UUID` / `INET6` / `INET4` 型）を 3 つのサーバーに流し、`SHOW CREATE` と、`dialect` の全クエリ（`internal/source/dialect.go`）の結果を比べた。さらに、現在のバイナリを 11.4 につなぎ、現状の挙動を確かめた。
  - 現状の挙動（確認済み）: 認証と接続は通る（`root` のパスワード認証）。その後 `SET SESSION show_create_table_verbosity = 0` が `Error 1193: Unknown system variable` で失敗し、`dialectFor` に着く前に終わる。この変数は MariaDB の 10.11 にも 11.4 にもない。`SET SESSION sql_mode = ''`、`sql_quote_show_create = 1`、`SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ`、`START TRANSACTION WITH CONSISTENT SNAPSHOT` は両方で通る。`dialectFor` の MariaDB 拒否は、この `SET` より後ろにあるので、今は効いていない（B-038 で順序を見直す）。
  - `dialect` のクエリ: `VIEW_TABLE_USAGE` だけが使えない（`ERROR 1109: Unknown table 'VIEW_TABLE_USAGE' in information_schema`。両バージョン）。`tables` / `columns` / `uniqueKeys` / `defColumns` / `defIndexes` / `defForeignKeys` / `defChecks` は、そのままの SQL で動き、列の形も同じ。代替は `information_schema.VIEWS.VIEW_DEFINITION`（`` `probe`.`p` `` のように修飾した名前で出る）の解析になるが、`SHOW CREATE VIEW` の本文（修飾なし）とは形が違う。解析で済ませるか、ビューの依存解決を別の方式にするかは B-038 で決める。
  - 同じ SQL でも**意味が違うもの**（`dialect` の SQL を直しても足りない）:
    - `COLUMN_DEFAULT`: 既定値が `NULL` の列（`DEFAULT NULL`）は、MySQL では SQL の `NULL` だが、MariaDB では**文字列 `"NULL"`**（`COLUMN_DEFAULT IS NULL` が 0）。既定値なしの `NOT NULL` 列は SQL の `NULL`。文字列の既定値は MySQL では `x`、MariaDB では**引用符つき** `'x'`（`a'b` は `'a''b'`）。式の既定値は `current_timestamp()`、`` (`id` + 1) ``、`uuid()` のように**式のテキストがそのまま**入り、`EXTRA` に `DEFAULT_GENERATED` が付かない（MySQL は `EXTRA = DEFAULT_GENERATED`）。ビューの列には `0` のような既定値が付くことがある。今の `defColumns`（`internal/source/def.go`）は `Valid` なら既定値とみなし、`DefaultExpr` を `EXTRA` の `default_generated` で決めるので、MariaDB では `NULL` 既定値を文字列 `NULL` として、式を文字列として扱い、SQLite / PostgreSQL 向けの出力を誤る。方言ごとに既定値の読み方を持つ必要がある。
    - `EXTRA`: `on update current_timestamp()`（MariaDB）と `on update CURRENT_TIMESTAMP`（MySQL）。現在のコードは小文字に直して比べるので影響しない。`VIRTUAL GENERATED` / `STORED GENERATED` / `INVISIBLE` は同じ。
    - `COLUMN_TYPE`: 整数に表示幅がつく（MariaDB `int(11)`、MySQL 8.0.19 以降 `int`）。`DATA_TYPE` は同じ（`int`）。`COLUMN_TYPE` を使う処理は表示幅を考える必要がある。
    - `TABLE_TYPE`: 通常のテーブルとビューのほかに、**`SEQUENCE`** と **`SYSTEM VERSIONED`**（システムバージョニングのテーブル）がある。今のコードは `BASE TABLE` と `VIEW` だけを拾う（`catalog.go`、`def.go`）ので、この 2 種は**黙って出力から落ちる**。「黙って落とさない」に反するので、B-038 でエラーにするか出力するかを決める。
  - `SHOW CREATE` の書式（コードは `SHOW CREATE TABLE` の本文を `schemafile` で正規化して使う）:
    - 既定値: `DEFAULT current_timestamp()`（小文字と括弧）、`ON UPDATE current_timestamp()`、`DEFAULT uuid()`、`DEFAULT (` `` `id` + 1 `` `)`。MySQL は `DEFAULT CURRENT_TIMESTAMP`、`DEFAULT (uuid())`、`DEFAULT ((` `` `id` + 1 `` `))`（二重括弧）。数値の既定値も MariaDB は `DEFAULT 0`、MySQL は `DEFAULT '0'`。バイナリの既定値は `SHOW CREATE TABLE` では両方 `DEFAULT 'AB'` だが、`COLUMN_DEFAULT` は MariaDB が `'AB'`、MySQL が `0x4142`。
    - 整数の表示幅（`int(11)`）、`CHECK (` `` `n` >= 0 `` `)`（MySQL は二重括弧 `((` `` `n` >= 0 `` `))`）、生成列 `GENERATED ALWAYS AS (` `` `n` + 1 `` `)`（MySQL は二重括弧）。
    - `INVISIBLE`: MariaDB は `` `hidden` int(11) INVISIBLE DEFAULT NULL ``（コメントに包まない）。MySQL は `` `hidden` int DEFAULT NULL /*!80023 INVISIBLE */ ``。
    - 外部キー: 既定の `ON UPDATE RESTRICT` は MariaDB では出ない（MySQL は `ON DELETE CASCADE ON UPDATE RESTRICT` と書く）。意味は同じ。
    - 降順インデックスは `KEY ` `` `k_desc` `` ` (` `` `name` `` ` DESC)` で、両方とも同じ。接頭辞キーも同じ。
    - JSON: MariaDB の `JSON` は別名で、`SHOW CREATE TABLE` は `` `doc` longtext CHARACTER SET utf8mb4 COLLATE utf8mb4_bin DEFAULT NULL CHECK (json_valid(`doc`)) `` と出る。`information_schema.COLUMNS` の `DATA_TYPE` は `longtext`（`json` ではない）で、`TABLE_CONSTRAINTS` に列と同じ名前の CHECK（`doc`）が増える。値の読み出しは文字列のまま（`{"a": 1,   "b": [1,2]}` の空白もそのまま。MySQL の `JSON` は正規化された表記で返る）。
    - 照合順序: 10.11 の既定は `utf8mb4_general_ci`、11.4 の既定は `utf8mb4_uca1400_ai_ci`（`SHOW CREATE DATABASE` と `SHOW CREATE TABLE` の `COLLATE=`）。MySQL 8.4 は `utf8mb4_0900_ai_ci`。MariaDB の出力を MySQL に流すと、`utf8mb4_uca1400_ai_ci` が MySQL にないので失敗する。MySQL の出力を MariaDB に流しても `utf8mb4_0900_ai_ci` がなく失敗する。`SHOW CREATE DATABASE` の末尾にある `/*!80016 DEFAULT ENCRYPTION='N' */` は MariaDB にはない。
    - `SHOW CREATE VIEW`: 結果の 2 列目が定義である点は同じ。ビュー本文は MariaDB が `on(` `` `c`.`pid` = `p`.`id` `` `)`、MySQL が二重括弧。`character_set_client` と `collation_connection` は MariaDB が `utf8mb3` 系、MySQL が `latin1` 系（接続のセッション値による）。
  - MariaDB だけにあるもの: シーケンス（`CREATE SEQUENCE`。`SHOW CREATE SEQUENCE` と、1 行のテーブルのような `SELECT *`。`SHOW CREATE TABLE` は `SEQUENCE=1` で出る）。システムバージョニング（`WITH SYSTEM VERSIONING`。`SHOW CREATE TABLE` の末尾に付き、`SELECT *` は現在の行だけで履歴行は返らない。`FOR SYSTEM_TIME ALL` では 2 行。行の開始・終了の列は `information_schema.COLUMNS` に出ない）。`UUID` / `INET6` / `INET4` 型（`DATA_TYPE` は `uuid` / `inet6` / `inet4`。値はテキストで読める。`HEX(u)` は大文字の 16 進）。
  - 確認していないこと: `FLUSH TABLES WITH READ LOCK` と非 InnoDB（Aria など）の挙動、権限の違い、`ed25519` などの認証プラグイン、MariaDB 10.6 以前、MySQL 8.0 とのデータの読み出し差（`DECIMAL`、`FLOAT`、`BIT`、日時の小数秒）。
  - 方針: **`dialect` に集約する**。ただし `dialect` は今のところ SQL 文字列だけなので、**SQL に加えて、結果の読み方を持つ**必要がある。具体的には、(1) セッションの設定（`show_create_table_verbosity` を MySQL だけにする）、(2) ビュー依存の取得（`VIEW_TABLE_USAGE` か、`VIEW_DEFINITION` の解析）、(3) 既定値の読み方（`NULL` の文字列、引用符、式の判定）、(4) 対応しない `TABLE_TYPE`（`SEQUENCE` / `SYSTEM VERSIONED`）の扱い。それ以外のコードに MariaDB 固有の分岐は入れない。出力の書式の差（`SHOW CREATE TABLE` の本文）は、MySQL 向け出力では**そのまま MariaDB の書式で出す**（MariaDB から MariaDB へ戻すための出力とし、MySQL への互換変換はしない）。照合順序の非互換は、README に注意として書く。
- 【差異あり】MySQL 5.7 と 8.x の差異（B-039。確認日: 2026-11-10。`mysql:5.7`（5.7.44）を、比較用の `mysql:8.4`（8.4.13）と並べて確認した。`show_create_table_verbosity` だけ `mysql:5.7.21` でも確認した）。コードは変えていない。
  - 方法: B-037 と同じ流れ。生成列（`VIRTUAL` / `STORED`）、JSON、BIT、BLOB、DECIMAL、`DATETIME(3)`、`TIMESTAMP(6)`、外部キー、接頭辞インデックス、MyISAM、2 段のビューを持つ DB を両方に作り、`SHOW CREATE` と `dialect` の全クエリの結果を比べた。さらに、5.7 の `dialectFor` の拒否だけを外した一時的なバイナリ（リポジトリには入れていない）で `--target mysql` / `sqlite` / `postgres` の出力を 8.4 と比べ、5.7 の出力を 5.7 と 8.4 に流して復元した。5.7 のイメージは `linux/amd64` のみで、arm64 の Docker では `--platform linux/amd64`（エミュレーション）で起動した。
  - 現状の挙動（確認済み）: 接続とセッション設定は通り、`dialectFor` が「8.0 以上が必要」で拒否する。拒否を外して試すと、次に `VIEW_TABLE_USAGE` で `Error 1109: Unknown table 'VIEW_TABLE_USAGE' in information_schema` が出て失敗する。
  - `dialect` のクエリ（5.7.44）: `VIEW_TABLE_USAGE` だけが使えない。`tables` / `columns` / `uniqueKeys` / `defColumns` / `defIndexes` / `defForeignKeys` / `defChecks` は、そのままの SQL でエラーなく動き、列の形も同じ。`INVISIBLE` 列、関数インデックス、降順インデックスは 5.7 にない（`INVISIBLE` と関数インデックスは構文エラー。`DESC` は構文は通るが無視され、`SHOW CREATE TABLE` にも出ない）。CHECK は構文は通るが無視され、`TABLE_CONSTRAINTS` に出ない（`defChecks` は 0 行で、エラーにならない）。生成列は 5.7.6 以降にあり、`EXTRA` は `VIRTUAL GENERATED` / `STORED GENERATED` で 8.x と同じ。
  - ビュー依存の代替: `information_schema.VIEWS.VIEW_DEFINITION` は、from 句のテーブルとビューを `` `probe`.`p` `` のようにスキーマで修飾して出す（列の参照は、ビューへのものは修飾されず `` `v1`.`name` ``）。B-038 の `viewDefinitions`（`` `schema`.`name` `` を探す）を、そのまま使って 5.7 でも正しく順序が取れた（2 段のビュー `v2` → `v1` → `p`）。
  - セッション設定: `SET SESSION show_create_table_verbosity = 0` は **5.7.22 から**ある。5.7.21 では `Error 1193: Unknown system variable` で失敗する。5.7.44 では通る（既定は `OFF`）。`sql_mode = ''`、`sql_quote_show_create = 1`、`time_zone`、`NAMES utf8mb4`、`TRANSACTION ISOLATION LEVEL REPEATABLE READ`、`START TRANSACTION WITH CONSISTENT SNAPSHOT` は 5.7.44 で通る（5.7.21 では `show_create_table_verbosity` の失敗しか見ていない。残りは未確認）。`FLUSH TABLES WITH READ LOCK` も 5.7.44 で通った（MyISAM の表がある DB で、`--no-lock` なしのダンプが成功）。
  - 同じ SQL でも**意味が違うもの**（`dialect` の SQL を直しても足りない）:
    - `COLUMN_DEFAULT` の式: 5.7 の `EXTRA` には `DEFAULT_GENERATED` が付かない（8.4 は `DEFAULT_GENERATED on update CURRENT_TIMESTAMP`）。`TIMESTAMP` / `DATETIME` の `DEFAULT CURRENT_TIMESTAMP` は `COLUMN_DEFAULT` に文字列 `CURRENT_TIMESTAMP`（精度つきは `CURRENT_TIMESTAMP(6)`。`NOW()` は `CURRENT_TIMESTAMP` に正規化される）として入るだけで、式かどうかを示す印がない。5.7 の既定値の式はこの `CURRENT_TIMESTAMP[(n)]` だけ（括弧つきの式の既定値は 8.0.13 から）。今の `mysqlColumnDefault` は `EXTRA` の `default_generated` だけで式を決めるので、5.7 では**式を文字列として扱う**。実際に、5.7 を `--target sqlite` で出すと `` `ts` TEXT NOT NULL DEFAULT 'CURRENT_TIMESTAMP' ``（`TIMESTAMP(6)` なら `'CURRENT_TIMESTAMP(6)'`）と**固定の文字列**になり、8.4 の `DEFAULT CURRENT_TIMESTAMP` と違う（行を入れたときに時刻にならない）。`--target postgres` では既定値が出ず、警告になる（8.4 は `DEFAULT CURRENT_TIMESTAMP`）。`--target mysql` は `SHOW CREATE TABLE` の本文を使うので影響しない。方言ごとの既定値の読み方（B-038 で入れた `columnDefault`）で、`DATA_TYPE` が `timestamp` / `datetime` で、`COLUMN_DEFAULT` が `CURRENT_TIMESTAMP` で始まるものを式にすれば足りる。ただし `columnDefault` は今 `DATA_TYPE` を受け取らないので、引数を足す必要がある（`varchar` の `DEFAULT 'CURRENT_TIMESTAMP'` と区別するため）。
    - `REFERENTIAL_CONSTRAINTS` の規則: 外部キーに `ON UPDATE` を書かないとき、5.7 は `UPDATE_RULE = RESTRICT`、8.4 は `NO ACTION`（`DELETE_RULE` も同様）。`SHOW CREATE TABLE` はどちらも何も書かない。SQLite 向けの出力は、5.7 が `ON UPDATE RESTRICT`、8.4 が `ON UPDATE NO ACTION` になり、**同じスキーマでもバージョンで出力が変わる**（意味は、即時チェックの外部キーでは実質同じ）。PostgreSQL 向けも同じ規則を使う。5.7 の `RESTRICT` を `NO ACTION` に直すかは、B-040 で決める。
    - `COLUMN_TYPE`: 整数に表示幅がつく（`int(11)`、`bigint(20) unsigned`、`tinyint(3) unsigned`、`mediumint(9)`、`year(4)`）。MySQL 8.0.19 以降は付かない。SQLite / PostgreSQL 向けの型の対応は、5.7 の表示幅つきの型でも 8.4 と**同じ出力**だった（`tinyint(1)` の扱いを含む。差分なし）。
  - `SHOW CREATE` の書式（`--target mysql` の出力の差。データファイルは 5.7 と 8.4 で**バイト単位で一致**した。時刻の値を除く）:
    - 整数の表示幅（上）。`utf8mb4` の列と表の `COLLATE` は、5.7 では既定の照合順序なら出ない（8.4 は `utf8mb4_0900_ai_ci` を書く）。
    - 既定の文字セット: 5.7 の `character_set_server` は `latin1`（`latin1_swedish_ci`）。`CREATE DATABASE` と `CREATE TABLE` に `DEFAULT CHARSET=latin1` が出る。接続は `SET NAMES utf8mb4` なので、`latin1` の列でもデータは `utf8mb4` で正しく読める（日本語や 4 バイト文字は `utf8mb4` の列で一致した。`latin1` の列に入る文字は `latin1` の範囲）。
    - `CREATE DATABASE` の末尾の `/*!80016 DEFAULT ENCRYPTION='N' */` は 5.7 にはない。
    - 生成列の式（`GENERATED ALWAYS AS ((` `` `n` + 1 `` `))`）、`DEFAULT '0'`、外部キー、接頭辞キー、`SHOW CREATE VIEW` の本文は、8.4 と同じ。CHECK と降順は、サーバーが捨てるので出ない。
  - 往復（確認済み）: 5.7 の出力（`--target mysql`）を、新しい 5.7 と新しい 8.4 の両方に流して、エラーなく復元でき、行数と値（`BIT`、`BLOB`、JSON、`DATETIME(3)`、文字列のエスケープ）が一致した。`int(11)` の表示幅は 8.4 で受け付けられた。
  - 確認していないこと: 5.7.44 以外の 5.7（5.7.21 は `SET` だけ。JSON は 5.7.8 から、生成列は 5.7.6 から、それより前は対象外）、5.6 以前、`FLUSH TABLES WITH READ LOCK` の非 InnoDB 以外の影響、グローバルに `show_create_table_verbosity = ON` と設定された 5.7.22 以降のサーバー（`SET` を省くと、その設定が `SHOW CREATE TABLE` に出る）、`lower_case_table_names` が 0 以外の 5.7、`mysql_native_password` 以外の認証、権限の違い、`DECIMAL` / `FLOAT` などの値の読み出し差（確認した値は `DECIMAL(10,2)` の `1.50` と `FLOAT` の `0.1` だけ）。
  - 方針（(2) は B-141 で変更: 5.7 も `show_create_table_verbosity` の `SET` を送り、エラー 1193 だけ無視する。以下の「外す」の記述は当時のもの。5.6 の項と 5.5 の項の「送らない」も同じ）: **`dialect` に集約する**（MariaDB と同じ）。5.7 向けの `mysql57` を、`mysql8` を元にした差し替えで作る。具体的には、(1) ビュー依存を `viewDefinitions` にする（B-038 のものを再利用）、(2) セッション設定から `show_create_table_verbosity` を外す（5.7.21 以前で失敗するため。5.7 は版を見分けずに外す。5.7.22 以降でグローバルが `ON` のサーバーは未確認で、README に書く）、(3) 既定値の式の判定を、`DATA_TYPE` を見て `CURRENT_TIMESTAMP[(n)]` を式にする方式にする（`columnDefault` に `DATA_TYPE` を渡す）、(4) `INVISIBLE` / CHECK / 降順は 5.7 にないので変えなくてよい（クエリは空か、`NULL` を返す）。外部キーの規則（`RESTRICT` と `NO ACTION`）の正規化は B-040 で決める。それ以外のコードに 5.7 固有の分岐は入れない。出力の書式の差（`int(11)`、`latin1`）は、MariaDB と同じく**そのまま出す**（互換変換はしない）。テストで確認するのは 5.7.44 だけにする（それ以外の 5.7 は未確認として README に書く）。5.7 のイメージは amd64 のみなので、統合テストは `--platform linux/amd64` で起動する必要がある（arm64 の開発機ではエミュレーションになり、起動が遅い）。
- 【差異あり】MySQL 5.6 と 5.7 の差異（B-079。確認日: 2026-11-12。`mysql:5.6`（5.6.51。公式イメージの最後の版）を、比較用の `mysql:5.7.44` と `mysql:8.4` と並べて確認した）。コードは変えていない。結論: **5.6.51 は、拒否を外すだけで、5.7 向けの `dialect`（`mysql57`）のままダンプでき、出力は新しい 8.4 と MariaDB に復元できる**。5.6 だけの注意点は、TLS（下）とゼロ日付（下）。
  - 方法: B-039 と同じ流れ。`dialect` の全クエリ（`internal/source/dialect.go`）を同じ DB に流して 5.6 と 5.7.44 の結果を比べ、`SHOW CREATE` の本文を比べた。DB は、整数、`BIT`、`BLOB`（空を含む）、`DECIMAL`、`FLOAT`、`DATETIME(3)`、`TIMESTAMP(6)`、`YEAR`、文字列のエスケープ、日本語と 4 バイト文字、外部キー、接頭辞キー、`DESC` つきのインデックス、`CHECK`、MyISAM、`latin1` のテーブル、2 段のビュー、ゼロ日付を持つ。5.6 の拒否を外した一時的なバイナリ（`dialectFor` の条件を 5.6 まで緩めた 1 行だけ。リポジトリには入れていない）で、`--target mysql` / `sqlite` / `postgres` の出力を取り、5.7.44 と比べた。復元先は、新しい `mysql:8.4`、`mariadb:10.11`、`mariadb:11.4`（どれも初期化したてのコンテナで、`sql_mode` は既定の厳格モードのまま）。5.6 のイメージは `linux/amd64` のみで、arm64 の Docker では `--platform linux/amd64`（エミュレーション）で起動した。
  - 現状の挙動（確認済み）: 接続は通る（`root` のパスワード認証。`--ssl-mode` の既定 `preferred` は、5.6 のイメージが TLS 無効なので、警告もログもなく平文になる）。その直後に `dialectFor` が `unsupported server version "5.6.51": MySQL 5.7 or later (or MariaDB) is required` で拒否する。この拒否はセッション設定より前なので、`SET SESSION show_create_table_verbosity` の `Error 1193` には着かない（拒否を外して `mysql57` を使うときは、この `SET` を送らない。B-141 前の記述。今は送り、エラー 1193 だけ無視する）。
  - セッション設定（`mysql` クライアントで 5.6.51 に送って確認）: `show_create_table_verbosity` だけが `Error 1193: Unknown system variable` で失敗する（5.7.21 と同じ）。`sql_mode = ''`、`sql_quote_show_create = 1`、`time_zone`、`NAMES utf8mb4`、`TRANSACTION ISOLATION LEVEL REPEATABLE READ`、`START TRANSACTION WITH CONSISTENT SNAPSHOT`、`FLUSH TABLES WITH READ LOCK` は通る。`FLUSH TABLES WITH READ LOCK` は、MyISAM のテーブルがある DB で、`--no-lock` なしのダンプが成功することでも確認した。
  - `dialect` のクエリ（5.6.51）: `VIEW_TABLE_USAGE` だけが使えない（`ERROR 1109: Unknown table 'VIEW_TABLE_USAGE' in information_schema`。5.7 と同じ）。それ以外の 7 つは、そのままの SQL でエラーなく動き、**列の形も結果も 5.7.44 と同じ**だった（`diff` で差分なし。`int(11)` などの表示幅、`EXTRA` に `DEFAULT_GENERATED` が付かないこと、外部キーの規則が `RESTRICT` であることも同じ）。`CHECK` は構文は通るが捨てられ（`TABLE_CONSTRAINTS` に出ない）、`DESC` も無視される（`SHOW CREATE TABLE` に出ない）。どちらも 5.7 と同じ。生成列（5.7.6 から）、JSON（5.7.8 から）、`INVISIBLE`、関数インデックスは 5.6 にない（マニュアルによる。5.6 の実機では試していない）。ビュー依存は、`viewDefinitions`（`VIEW_DEFINITION` の `` `schema`.`name` ``）で、2 段のビュー（`v2` → `v1` → `p`）の順序が正しく取れた（`VIEW_DEFINITION` の書式は 5.7 と同じ）。
  - `SHOW CREATE` の書式（`--target mysql`）: 5.7.44 の出力と、**スキーマファイルもデータファイルもバイト単位で一致した**（ゼロ日付と暗黙の `TIMESTAMP` の表を足す前の DB で `diff -r`）。整数の表示幅、`year(4)`、`DEFAULT CHARSET=utf8mb4`（DB を明示したので。サーバーの既定は `latin1` で、5.7 と同じ）、`ENCRYPTION` のコメントがないことも同じ。
  - 小数秒（5.6.4 以降）: `DATETIME(3)` と `TIMESTAMP(6)`（`DEFAULT CURRENT_TIMESTAMP(6)` を含む）は、5.7 と同じ出力で、復元後も値が一致した（`2020-01-02 03:04:05.123`、`2021-01-01 00:00:00.500000`）。5.6.4 より前は対象外。
  - ゼロ日付（**5.6 の既定で起きやすい**）: 5.6 の既定の `sql_mode` は `NO_ENGINE_SUBSTITUTION` だけで、`0000-00-00` や `2020-00-10` が格納できる（5.7 / 8.x の既定は厳格モードで、同じ値を入れられない）。さらに、5.6 は `explicit_defaults_for_timestamp = OFF` で、`TIMESTAMP NOT NULL` の 2 つ目以降の列に `DEFAULT '0000-00-00 00:00:00'` が暗黙につく（5.7 の既定も `OFF` だが、厳格モードの CREATE で `Error 1067: Invalid default value` になる。5.6 の `CREATE TABLE ... (a TIMESTAMP, b TIMESTAMP)` はこうして作れ、`SHOW CREATE TABLE` に `DEFAULT '0000-00-00 00:00:00'` が出る）。本ツールは値をそのまま `'0000-00-00'` と出す（`--target mysql`）。復元は、データファイルとスキーマファイルが `SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO'` で始まり、厳格モードを外すので、8.4 と MariaDB の既定の厳格モードのサーバーでも通った（ゼロ日付の列も `DEFAULT '0000-00-00 00:00:00'` の列も、そのまま入った）。`--target sqlite` は、`TEXT` の列に `'0000-00-00 00:00:00'` をそのまま入れ、既定値も `DEFAULT '0000-00-00 00:00:00'` と出る（SQLite は日付を検査しない）。`--target postgres` は、ゼロ日付の既定値を警告して出さず（`default of column ... is not output`）、**ゼロ日付の値は `"0000-00-00 00:00:00" is not a date and time PostgreSQL accepts` のエラーで失敗する**（黙って落とさない。これは 5.6 に限らない今の挙動）。
  - TLS: 公式の `mysql:5.6` は、証明書を自動生成しない（5.7.6 から）ので `have_ssl = DISABLED` で起動する。このとき `--ssl-mode required` は `TLS requested but server does not support TLS` で失敗し、`preferred`（既定）は黙って平文になる。**証明書を設定すれば 5.6.51 は本ツールの下限（TLS 1.2）でつながる**: 自分で作った CA とサーバー証明書（RSA 2048。秘密鍵は従来の RSA 形式にして渡した。PKCS#8 で足りるかは未確認）を `--ssl-ca` / `--ssl-cert` / `--ssl-key` で渡して起動した 5.6.51 に、`--ssl-mode required` と `--ssl-mode verify-identity --ssl-ca` の両方でハンドシェイクと認証が通った（空の DB だったので、そのあとは `database "probe" not found`。TLS の上での全量のダンプは試していない）。`openssl s_client` では、TLS 1.2（`ECDHE-RSA-AES256-GCM-SHA384`）と TLS 1.1（`ECDHE-RSA-AES256-SHA`）の両方が通った。5.7.21（TLS 1.1 まで。B-082）と違い、5.6.51 は `--ssl-mode disabled` にしなくてよい。5.6.51 より前の版（TLS 1.2 を持たないものがありうる）は未確認。
  - 往復（確認済み）: 5.6 の出力（`--target mysql`）を、新しい 8.4（8.4.x）、MariaDB 10.11、MariaDB 11.4 に流して、どれもエラーなく復元でき、行の値が一致した（`BIT`、空と `0x00FF10` の `BLOB`、`DECIMAL(10,2)`、`FLOAT`（`0.1`）、`DATETIME(3)`、`TIMESTAMP(6)`、`YEAR`、文字列のエスケープ、日本語と 4 バイト文字、`NULL`、ゼロ日付、MyISAM、`latin1` のテーブル、外部キー、2 段のビュー）。ビューは、3 つの復元先とも `v1` と `v2` が作られ、`v2` が 2 行を返した（元と同じ行数。行の突き合わせまではしていない）。MariaDB は `int(11)` と `year(4)` を受け付け、8.4 は表示幅を捨てて `int` と `year` にする（値は同じ）。照合順序は復元先の既定（8.4 は `utf8mb4_0900_ai_ci`、MariaDB 10.11 は `utf8mb4_general_ci`、11.4 は `utf8mb4_uca1400_ai_ci`）になる（出力に `COLLATE` がないため）。
  - 確認していないこと: 5.6.51 以外の 5.6（5.6.4 より前は小数秒がない。`SET` と `dialect` は 5.6.51 だけ）、5.5 以前（B-080）、`--jobs` 2 以上と `--no-lock`（5.7 の節と同じく、未確認）、グローバルな `sql_mode` が厳格な 5.6、`lower_case_table_names` が 0 以外、`mysql_native_password` 以外の認証（`old_password` を含む）、権限の違い、TLS の上での全量のダンプ、`latin1` の列に入った UTF-8（8.4 で 14 節に記録した。5.6 では未確認）、`DECIMAL` / `FLOAT` の値の読み出し差（確認した値は上の 2 つだけ）。
  - 方針: **5.6 は `mysql57` をそのまま使う**。具体的には、(1) `dialectFor` の条件を 5.6 まで緩める（`major == 5 && minor` が 6 または 7。拒否のメッセージは「MySQL 5.6 or later」にする）。(2) `dialect` の中身は変えない（セッション設定、ビュー依存、既定値の読み方は 5.7 と同じでよい）。(3) 出力の書式の差（`int(11)`、`latin1`）は、5.7 と同じく**そのまま出す**。(4) テストで確認するのは 5.6.51 だけにする。5.7 と同じく専用のタスク（`mysql:5.6`、`--platform linux/amd64`）にして、`task test:integration` の既定には含めない。(5) README には、5.6 の注意（確認した版が 5.6.51 だけであること、TLS を有効にしないと `preferred` は平文になること、ゼロ日付が `--target postgres` で失敗すること）を書く。TLS の下限を下げる件は B-082、5.5 は B-080 で扱う。
- 【差異あり】MySQL 5.5 と 5.6 / 5.7 の差異（B-080。確認日: 2026-11-17。`mysql:5.5`（5.5.62。公式イメージの最後の版）を、比較用の `mysql:5.6`（5.6.51）と `mysql:5.7.44` と並べて確認した）。コードは変えていない。結論: **5.5.62 は、拒否を外すだけで、5.7 向けの `dialect`（`mysql57`）のままダンプでき、出力は 5.7.44 と（挿入時刻を持つ列を除いて）バイト単位で一致し、新しい 8.4 と MariaDB に復元できる**。5.5 だけの注意点は、TLS（下。本ツールの下限では**暗号化してつなげない**）と、`START TRANSACTION READ ONLY` がないこと。**確かめたのは 5.5.62 だけ**。
  - 方法: B-079 と同じ流れ。`dialect` の全クエリ（`internal/source/dialect.go`）とセッション設定を、同じ DB（整数、`BIT`、`BLOB`（空を含む）、`DECIMAL`、`FLOAT`、`YEAR`、`DATETIME`、`TIMESTAMP`（2 列目以降の暗黙の既定値を含む）、`'` と `\` を含む文字列、日本語、外部キー、接頭辞キー、`CHECK` と `DESC`、MyISAM、`latin1` のテーブル、2 段のビュー、ゼロ日付）を持つ 5.5.62、5.6.51、5.7.44 に流して、結果を `diff` で比べた。サーバーは、3 つとも `--character-set-server=utf8`（5.5 と 5.6 の既定は `latin1`）。5.5 の拒否を外した一時的なバイナリ（`dialectFor` の条件を 5.5 まで緩めた 1 行だけ。リポジトリには入れていない）で、5.5.62 と 5.7.44 から `--target mysql` / `sqlite` / `postgres` の出力を取って比べた。復元先は、新しい `mysql:8.4`、`mariadb:10.11`、`mariadb:11.4`（初期化したてのコンテナ。`sql_mode` は既定の厳格モード）。5.5 のイメージは `linux/amd64` のみで、arm64 の Docker では `--platform linux/amd64`（エミュレーション）で起動した。
  - 現状の挙動（確認済み）: 接続は通る（`root` のパスワード認証。`--ssl-mode` の既定 `preferred` は、公式イメージが TLS 無効（`have_ssl = DISABLED`）なので、警告もログもなく平文になる）。その直後に `dialectFor` が `unsupported server version "5.5.62": MySQL 5.6 or later (or MariaDB) is required` で拒否する（B-095 の後の文面。セッション設定より前）。5.5 を拒否する理由は、コードの上では版の判定だけで、5.5 の中身が理由ではない。
  - セッション設定（5.5.62 に送って確認）: 5.6 と同じ。`show_create_table_verbosity` だけが `Error 1193: Unknown system variable` で失敗する（`mysql57` はこの `SET` を送らない。B-141 前の記述。今は送り、エラー 1193 だけ無視する）。`sql_mode = ''`、`sql_quote_show_create = 1`、`max_sort_length`、`time_zone`、`NAMES utf8mb4`（5.5.62）、`TRANSACTION ISOLATION LEVEL REPEATABLE READ`、`START TRANSACTION WITH CONSISTENT SNAPSHOT`、`FLUSH TABLES WITH READ LOCK`、`lock_wait_timeout` は通る。`FLUSH TABLES WITH READ LOCK` は、MyISAM のテーブルがある DB で、`--no-lock` なしのダンプが成功することでも確認した。
  - `dialect` のクエリ（5.5.62）: `VIEW_TABLE_USAGE` だけが使えない（5.7 / 5.6 と同じ。`mysql57` は `VIEW_DEFINITION` から読む）。それ以外の 7 つのカタログのクエリと `SCHEMATA` / `ROUTINES` / `EVENTS` は、そのままの SQL でエラーなく動き、**列の形も結果も 5.6.51 と同じ**だった（`diff` で、差分は `TABLE_ROWS`（小さい InnoDB のテーブルの概数で、実行ごとに変わりうる）、`DEFAULT CURRENT_TIMESTAMP` に入った挿入時刻、5.5 に無い `@@explicit_defaults_for_timestamp` の読み出しだけ）。`SHOW CREATE DATABASE` / `TABLE` / `VIEW` の本文も 5.6.51 と同じ（`int(11)`、`year(4)`、`DEFAULT '0000-00-00 00:00:00'`、`character_set_client` と `collation_connection` の列）。`CHECK` は構文は通るが捨てられ、`DESC` は無視される（5.6 / 5.7 と同じ）。ビュー依存は `VIEW_DEFINITION` で、2 段のビューの順序が取れた。
  - 5.5 にないもの（実機で確認）: `START TRANSACTION READ ONLY`（`Error 1064`。5.6.5 から。B-078 の検査が使う案が 5.5 では通らない。13.6 の 3 つの保証のうち 2 つ目は、5.5 では省く）、小数秒（`DATETIME(3)` は `Error 1064`。5.6.4 から）、生成列（`Error 1064`）、`JSON`（`Error 1064`）、`@@explicit_defaults_for_timestamp`（`Error 1193`。5.6.6 から）。`mysqldance` は、これらのどれも使わない（`dialect` が送る文に `READ ONLY` はない）。
  - 5.5 の既定値: `sql_mode` は空（厳格でない）なので、ゼロ日付は 5.6 と同じく格納できる。`TIMESTAMP NOT NULL` の 2 列目以降に `DEFAULT '0000-00-00 00:00:00'` が暗黙につく（`SHOW CREATE TABLE` に出る）。5.5 は `explicit_defaults_for_timestamp` がなく、常に `OFF` 相当。`--target mysql` と `sqlite` の出力は 5.6 と同じ形で、`--target postgres` はゼロ日付の値で `is not a date and time PostgreSQL accepts` のエラーになる（5.7 と同じ。黙って落とさない）。
  - `SET NAMES utf8mb4`: 5.5.62 は通り、`@@character_set_client` が `utf8mb4` になる。`utf8`（3 バイト）の列の日本語（`日本語テスト`）は、`utf8mb4` の接続で読んで、そのまま復元できた（`HEX` が一致）。**5.5.3 より前**は、`utf8mb4` がない（マニュアルによる）。実機は**未確認**: 公式の `mysql` イメージの 5.5 のタグは 5.5.40（2015 年）が最も古く（Docker Hub のタグ一覧で確認）、5.5.3 より前の版も 5.1 以前もない。存在しない文字集合への `SET NAMES` が `Error 1115 (42000): Unknown character set` になることだけ、5.5.62 に `SET NAMES utf8mb5` を送って確認した。
  - TLS: 公式の `mysql:5.5` は、5.6 と同じく証明書を自動生成しないので `have_ssl = DISABLED` で起動し、`--ssl-mode required` は `TLS requested but server does not support TLS` で、`preferred` は黙って平文になる。**証明書を設定しても、本ツールは 5.5.62 に暗号化してつなげない**: 自分で作った CA とサーバー証明書（RSA 2048。秘密鍵は従来の RSA 形式。`mysql` ユーザーが読める権限にしないと `Unable to get private key` で `have_ssl = DISABLED` のまま）で起動すると `have_ssl = YES` になるが、5.5.62 は **TLS 1.0 だけ**を話す（`openssl s_client` で、TLS 1.0 は `DHE-RSA-AES256-SHA` で通り、TLS 1.1 と 1.2 は `unsupported protocol`。TLS 1.0 は、手元の OpenSSL 3 では `-cipher 'DEFAULT:@SECLEVEL=0'` と `-legacy_server_connect` が要った）。本ツールは `--ssl-mode required` でも `preferred` でも `unexpected EOF` で失敗する（TLS 1.2 の ClientHello をサーバーが黙って切る。`preferred` は、サーバーが TLS を使えると言った後は平文に戻らない）。つなげるのは `--ssl-mode disabled`（平文）だけ。TLS の下限を下げる案は B-082。5.5.62 が TLS 1.0 までなので、B-082 の案が `TLS 1.1` までしか下げないなら、5.5 は救えない。
  - 往復（確認済み）: 5.5.62 の出力（`--target mysql`）を、新しい 8.4（8.4.x）、MariaDB 10.11、MariaDB 11.4 に流して、どれもエラーなく復元でき、行の値が一致した（`BIT`、空と `0x00FF10` の `BLOB`、`DECIMAL(10,2)`、`FLOAT`（`0.1`）、`YEAR`、`'` と `\` を含む文字列、日本語、`NULL`、ゼロ日付、MyISAM、`latin1` のテーブル、外部キーの表、2 段のビュー（`v1` と `v2` が作られ、3 行で `SUM(id)` が元と同じ）。3 つの復元先どうしでも、行は同じ）。`DEFAULT CHARSET=utf8` は、8.4 と MariaDB の両方で `utf8mb3` になる（`SHOW CREATE TABLE`。照合順序は `utf8mb3_general_ci` で、元と同じ）。`int(11)` と `year(4)` は、8.4 が表示幅を捨てて `int` と `year` にする（値は同じ）。
  - 5.7.44 との出力の比較: 5.5.62 と 5.7.44 の出力（`--target mysql` / `sqlite` / `postgres`）は、`DEFAULT CURRENT_TIMESTAMP` の列に入った**挿入時刻**だけが違い、それ以外は全ファイルがバイト単位で一致した（`postgres` は、どちらもゼロ日付で同じエラー）。
  - 確認していないこと: 5.5.62 以外の 5.5（5.5.3 より前は `utf8mb4` がない。5.5.40〜5.5.61 は公式イメージにあるが試していない）、5.1 以前（公式イメージがない）、TLS 1.0 の上での全量のダンプ（本ツールが TLS 1.0 を話せない）、`--jobs` 2 以上と `--no-lock`、グローバルな `sql_mode` が厳格な 5.5、`lower_case_table_names` が 0 以外、`mysql_native_password` 以外の認証（`old_password`）、権限の違い、`latin1` の列に入った UTF-8、トリガー・ルーチン・イベントの `SHOW CREATE`（今回の DB に無い）、`DECIMAL` / `FLOAT` の値の読み出し差（確認した値は `DECIMAL(10,2)` と `FLOAT` の少数だけ）、5.5 のサーバーの `max_sort_length` の挙動（`SET` が通ることだけ確認）。
  - 方針案: (1) **5.5.3 以降は `mysql57` をそのまま使える**。実装するなら、`dialectFor` の条件を `minor` が 5 から 7 までにし（拒否の文面は「MySQL 5.5 or later」）、`dialect` の中身は変えない（B-095 と同じ形）。(2) **5.5.3 より前は、対応しない（拒否のまま）**。`utf8` で読む案（`SET NAMES utf8`。`utf8mb4` の列が 5.5.3 より前にないので、読んで落とす文字はない）は、実機がなく（公式イメージが 5.5.40 以降だけ）、README の「Tested」の基準を満たせないので取らない。拒否の文面は、版の判定を `5.5.3` まで細かく見る必要があるので、実装の項目で決める。需要が見えたら、実機（自前のビルドなど）で確かめる項目を別に積む。(3) 5.5 は TLS 1.0 までなので、**当面は `--ssl-mode disabled`（平文）だけ**。README に、平文であることと、B-082 の結論を待つことを書く（5.6 の注意に足す）。(4) テストは 5.5.62 だけにし、専用のタスク（`mysql:5.5`、`--platform linux/amd64`、`--ssl-mode disabled`）にして、`task test:integration` の既定には含めない。(5) B-078 の検査（13 節）は、5.5 では `START TRANSACTION READ ONLY` を省く（13.6）。(6) 5.1 以前は、公式イメージがなく、対象外のままにする。実装は別の項目として積んだ（B-158）。
- 【確認済み】SQLite 向け出力を `sqlite3` コマンドで復元できること（B-069。確認日: 2026-11-12。`mysql:8.0` / `mysql:8.4` から出力）。
  - 方法: 統合テスト `TestSQLiteRestoreWithCommand` と `TestSQLiteRestoreWithCommandSplitTable`（`internal/dump/sqlite_cli_test.go`）。README と同じ `LC_ALL=C cat *.sql | sqlite3 file` で復元し、`modernc.org/sqlite` で開いて、`modernc` での復元と同じ表・問い合わせで MySQL と値を比べた。`sqlite3` の標準エラー出力が空でなければ失敗にする（`sqlite3` は失敗した文のあとも続けるため）。`sqlite3` が無い環境は skip し、CI（`integration.yml`）はログに skip の文言が残れば失敗にする。
  - 結果: 手元の `sqlite3` 3.46.1 で、両バージョンとも行数と値が一致した。CI（`ubuntu-latest`。Ubuntu 26.04）の `sqlite3` も 3.46.1 で、同じ 2 つのテストが通った（PR の CI のログで確認）。さらに Docker の `ubuntu:14.04`（`sqlite3` 3.8.2）に、`sample_main` の出力を流して、エラーなしで全表が復元できた。`ubuntu:12.04`（3.7.9）は、データファイルの `INSERT` が `near ",": syntax error` で失敗した。
  - 出力が使う構文のうち新しい版で入ったもの: 複数行の `INSERT ... VALUES (...),(...)`（3.7.11）、`char()`（3.7.16。改行を含む文字列。SQLite のリリースノートによる。3.7.16 そのものでは未確認）。それ以外（`PRAGMA foreign_keys`、`BEGIN` / `COMMIT`、`X'..'`、`CAST`、`DESC` つきのインデックス、`ON DELETE` / `ON UPDATE`、`DEFAULT CURRENT_TIMESTAMP`）はこれより古い版から使える。**最低の版は 3.7.16**（実機で通ったのは 3.8.2 から）。
  - 確認していないこと: 3.7.16〜3.8.1 の実機。古い版では 1 文の長さの上限（`SQLITE_MAX_SQL_LENGTH`）の既定が 1,000,000 バイトで、`INSERT` の上限の既定（`MaxInsertBytes` = 1048576）より小さい版がありうる。3.8.2 での動作は確かめていない（3.46.1 は 1,000,000,000）。
- 【差異あり】SQLite 向け出力を libSQL（`sqld`）と Cloudflare D1（ローカルの `wrangler`）に復元できるか（B-076。確認日: 2026-11-16。出力は `mysql:8.4` の `sample_main`（9 表、2 ビュー、37 行）から `--target sqlite` で取った）。コードは変えていない。結論: **libSQL はそのまま通る。D1 は、そのままでは通らない（`BEGIN` / `COMMIT` と外部キーの扱い）。ローカルの `wrangler` では、出力を 1 つのファイルにまとめて手で直せば通った。実サービスの D1 は未確認**。
  - 方法（libSQL）: Docker の `ghcr.io/tursodatabase/libsql-server:latest`（arm64 の Docker で確認。`sqld` 0.24.33、`sqlite_version()` は 3.47.0）を `-p 8080` で起動し、HTTP の `/v2/pipeline` に、出力ファイルを名前順に 1 つずつ `sequence` のリクエストで流した（クライアントは標準ライブラリだけの Python。`libsql` のクライアントは使っていない）。値の比較は、同じファイルを `sqlite3` 3.46.1 に流した結果（B-069 で MySQL と一致を確認済みの経路）と、全表・全ビューの全行を型つきで突き合わせた。MySQL とは行数を直接比べた。
  - 結果（libSQL）: 15 文のスキーマファイルと 9 つのデータファイルが、**変更なしで、エラーなしに**通った。全 9 表と 2 ビューで、行数と値が `sqlite3` の復元と一致し、行数は MySQL（4、3、2、2、3、3、6、2、12）とも一致した。外部キー（`parent` への参照）、`origin = 'c'` のインデックス、`PRAGMA foreign_keys` は復元後も `sqlite3` と同じ。ひとつの `sequence` で 65 MB（85,000 行。`INSERT` は 1 MB ずつ）を送っても通った。
  - 差（libSQL）: HTTP の応答が `REAL` の `-2.25e-300` を `-2.2499999999999997e-300` と返す（サーバー内の値は `=` で同じ、`printf('%.17g')` も同じ。JSON への書き出しだけの差。比較は有効数字 15 桁で行った）。それ以外の差はない。
  - 方法（D1）: `pnpm --package=node@22 --package=wrangler@4.162.0 dlx wrangler d1 execute DB --local --config <wrangler.jsonc> --persist-to <dir> --file <file>`（リポジトリに依存は足していない。`wrangler` 4.162.0 は Node.js 22.12 以上を要求し、手元の 20.19.2 では起動しないので、`node@22` も一緒に渡した）。D1 の設定は `d1_databases` に 1 つ書いただけ。値の比較は、`quote()` で文字列にして `sqlite3` の結果と突き合わせた（`wrangler` の JSON は `BLOB` を `"[0, 1, 2]"` の文字列にして返すため）。
  - 結果（D1。そのまま、1 ファイルずつ）: スキーマファイルは通る（15 文）。**データファイルは、`BEGIN` の行で `To execute a transaction, please use the state.storage.transaction() ... instead of the SQL BEGIN TRANSACTION or SAVEPOINT statements` と拒否される**（9 ファイル全部）。
  - 結果（D1。`BEGIN;` と `COMMIT;` の行だけ除く）: 6 ファイルは通るが、**`child`、`cyc_a`、`cyc_b` は `FOREIGN KEY constraint failed` で失敗する**。D1 は外部キーを常に検査し、`PRAGMA foreign_keys=OFF` は効かない。データファイルは名前順（`child` が `parent` より前）なので、親の行が入る前に子の行が入る。
  - 結果（D1。さらに `PRAGMA foreign_keys=OFF;` を `PRAGMA defer_foreign_keys=on;` に替える）: ファイルを 1 つずつ流すと、3 ファイルは `internal error; reference = ...` で失敗する（別々の実行なので、遅延させた検査が実行の終わりに残るため、と推測。理由は確かめていない）。
  - 結果（D1。通った形）: **スキーマ 1 つとデータ 9 つを 1 つのファイルにつなぎ、`BEGIN;`・`COMMIT;`・`PRAGMA foreign_keys` の行を除き、先頭に `PRAGMA defer_foreign_keys=on;` を足して 1 回で流す**と、24 文がエラーなしに通り、全 9 表と 2 ビューで行数と値が `sqlite3` の復元と一致した（`BLOB`、`NULL`、日本語、`-2.25e-300` を含む）。ファイルを 1 つにしたので、循環した外部キー（`cyc_a` と `cyc_b`）も入った。
  - 確認していないこと（D1）: **実サービスの D1**（`--remote`）。ローカルの `wrangler` は、実サービスとは別の実装なので、`BEGIN` を拒否することは実サービスの挙動の根拠にならない（実サービスの制限は、Cloudflare のドキュメントにある 1 文の長さの上限（100 KB と記憶している。未確認）などを確かめていない）。本ツールの `INSERT` は最大 1 MiB（`MaxInsertBytes` = 1048576）なので、上限があれば、大きい表は通らない可能性がある。ローカルの `wrangler` で 100 KB を超える `INSERT` は試していない。大きい表（行数が多く、`INSERT` が複数に分かれるもの）、`wrangler d1 execute` の `--file` の大きさの上限、`sqld` の認証つきの構成、`libsql` のクライアント（Hrana の WebSocket）と `sqlite3` 互換のシェルからの復元、複数のデータベース（`sample_second` と `サンプル`）、1 表が複数のファイルに分かれる出力は試していない（libSQL に流した大きい `INSERT` は、本ツールの出力ではなく、手で作った 1 MB ずつの `INSERT`）。
  - 方針案（対応するかどうかは別項目で決める）: D1 向けには、出力を `BEGIN` / `COMMIT` と `PRAGMA foreign_keys` なしにし、`defer_foreign_keys` を使い、全体を 1 つのファイルにするモードが要る。実サービスの上限を確かめてから決める。いまの出力を変えると、`sqlite3` と `modernc` への復元の保証が変わるので、`--target` の別の名前（例: `d1`）にするのが安全。
- 【確認済み】`--target d1` の出力をローカルの Cloudflare D1（`wrangler` 4.162.0）に復元できること（B-259。確認日: 2026-12-28。出力は `mysql:8.4` から取った）。
  - 方法: `task test:integration:d1`（`task test:integration` には含めない。MySQL は `mysql:8.4` のコンテナ）。テストは `internal/dump/d1_wrangler_test.go` の `TestD1WranglerRestore`。Docker の node 公式イメージ `node:22.24.0-bookworm@sha256:9e8b1147e80ab337b0f2f41bfac690fea276ca07260da6131096cee403152d63` のコンテナの中に `npm install` で入れた `wrangler` 4.162.0 の `d1 execute DB --local --config <wrangler.json> --persist-to <dir> --file <db>.d1.sql` を実行する（`WRANGLER_SEND_METRICS=false`。リポジトリに `package.json` / lockfile は作らない）。`wrangler` 4.162.0 が固定する `workerd` 1.20261113.1 は、仮想アドレス空間が 39 ビットのホスト（この作業環境の Docker ホスト）で TCMalloc の `MmapAligned()` に失敗して起動しないので、npm の `overrides` で `workerd` を 1.20261223.1 に上げている（`task test:integration:d1` の `D1_WORKERD`、テストの `MYSQLDANCE_TEST_D1_WORKERD`）。行は `--persist-to` に作られた SQLite ファイルを `modernc.org/sqlite` で開いて読み、同じ `<db>.d1.sql` を `sqlite3` 3.46.1 で復元したものと、全表・全ビューの全行・全値を比べた（`BLOB`、`NULL`、日本語、`-2.25e-300` を含む）。11 節の `sample_main` に加え、99,999 バイトの `INSERT`（1 文）、複数の `INSERT` に分かれる表（`multi_insert` 300 行、2 文）、循環した外部キー（`cyc_a` / `cyc_b`）を流した。
  - 結果: 2 つのケース（`sample_main` と追加のフィクスチャ）が通り、全表・全ビューの全行・全値が `sqlite3` の復元と一致した。ローカルの D1 が拒否した文や、変わった値は無かった。`--target d1` の MySQL 8.4 の出力はローカルの D1 に通った。
  - 確認していないこと: 実サービスの D1（`--remote`）、MySQL 8.4 以外のソース、5 GiB を超えるファイル、30 秒の制限。
- 【確認済み】`--target postgres` の出力を PostgreSQL 14〜18 に復元できること（B-068。確認日: 2026-11-12。出力は `mysql:8.4` から取った）。
  - 方法: `task test:integration:postgres`（`PG_VERSIONS` で版を選べる。既定は `14 15 16 17 18`。`TESTFLAGS` の既定は `-run Postgres`）。版ごとに MySQL 8.4 と PostgreSQL のコンテナを起動し、`TestPostgres*`（`internal/dump/postgres_test.go`。出力を実機に復元して MySQL と行数・値を比べる）を実行する。`task test:integration` の既定は `postgres:17` のまま変えていない（`PG_IMAGE` で差し替えられる）。
  - 結果: 5 つの版すべてで、6 つの統合テスト（`TestPostgresRoundTrip`、`TestPostgresDeterministicAndMinimalDiff`、`TestPostgresSplitsLargeTable`、`TestPostgresThenMySQLDumpRemovesTheConstraintsFile`、`TestPostgresRefusesValuesItCannotHold`、`TestPostgresBooleanRuleOnThisServer`）が通った。通らない版はなかった。確かめた版は 14.24、15.19、16.15、17.11、18.6（Docker の `postgres:14`〜`postgres:18`）。MariaDB と 5.7 の出力を使う 2 つのテストは、この実行では skip される（元のサーバーが違うため）。
  - 最低の版: 出力が通る版は **14 以上**（実機で確かめた範囲）。13 以前は確かめていない。README に版の制限は書かない（通らない版がないため）。
- 【確認済み・修正済み】`--target postgres` の `real` / `double precision` が、`-0` を含めて復元後に同じビットに戻るか（B-092。確認日: 2026-11-17。PostgreSQL 17（`postgres:17`）。出力は `mysql:8.4` から取った）。結論: **`-0` だけが `+0` に戻り、それ以外は一致した。`-0` は直した。**
  - 方法: `TestPostgresFloatDoubleRoundTrip`（`internal/dump/postgres_float_test.go`。`task test:integration` に入る）。MySQL の `FLOAT` / `DOUBLE` 15 行（`0.1`、`FLOAT` の最大値 `3.4028235e38` と `DOUBLE` の最大値、最小の正規化数、`2^24` 前後、`9007199254740993`、`-0`、`FLOAT` と `DOUBLE` のサブノーマル数）を、バイナリプロトコルでビット列のまま入れ、ダンプ → PostgreSQL に復元し、`float4send` / `float8send`（バイト列。`-0` と `0` を区別できる）の 16 進を、MySQL から読んだビット列と比べる。
  - 直す前: 14 行が一致し、`-0`（`FLOAT` も `DOUBLE` も）だけが `00000000` / `0000000000000000`（`+0`）に戻った。原因は MySQL と同じで、サーバーが出す `-0` が、PostgreSQL では整数 `0` の単項マイナスになること。**`-0e0` も直らない**: 数値リテラルの `-0e0` は `numeric` の `0`（`numeric` に負のゼロはない）の単項マイナスで、`real` に入ると `+0` になるため、MySQL 向けの `-0e0`（B-059）は PostgreSQL では使えない。
  - 直した後: 引用符つきの `'-0'`（`float4in` / `float8in` が読むので、符号が残る）と出す。15 行すべてが一致した。`FLOAT` は B-059 で正確な最短表記になっているので、`real` に戻る（最大値も含めて一致。`3.4028235e+38` は `real` として範囲内）。変えたのは `sqlvalue.PGFloat`（新設）と `internal/writer/postgres.go` の型の対応だけで、MySQL と SQLite 向けの出力は変わらない。
  - 列の既定値: 既定値も同じリテラルを通る。MySQL 8.4 は `DEFAULT -0` を整数 `0` として保存し（`+0`）、`DEFAULT '-0'` は `-0` で保存する。復元した PostgreSQL 17 は、どちらも MySQL と同じビット列になった（`TestPostgresFloatNegativeZeroDefault`。既定値で入れた行を比べる）。
  - 他の版: `task test:integration:postgres`（14、15、16、17、18。出力は `mysql:8.4`）で、2 つのテスト（`TestPostgresFloatDoubleRoundTrip`、`TestPostgresFloatNegativeZeroDefault`）を含む `TestPostgres*` が全て通った。
  - 確認していないこと: PostgreSQL 14 より前の版、`NaN` と `Infinity`（MySQL の `FLOAT` / `DOUBLE` に入らない）、`DECIMAL` の `-0`（`numeric` に負のゼロはなく、MySQL の `DECIMAL` も `-0` を `0` にする）。
- 【確認済み・直せない】`--target sqlite` の `REAL` が、`-0` を含めて復元後に同じビットに戻るか（B-093。確認日: 2026-11-17。`/usr/bin/sqlite3` 3.46.1 と `modernc.org/sqlite` v1.62.0。出力は `mysql:8.0` / `mysql:8.4` から取った）。結論: **`-0` だけが `+0` に戻り、それ以外は一致した。`-0` はリテラルを変えても直せない。**
  - 方法: `TestSQLiteFloatDoubleRoundTrip`（`internal/dump/sqlite_float_test.go`。`task test:integration` に入る）。B-092 と同じ 15 行を、バイナリプロトコルでビット列のまま MySQL に入れ、ダンプ → SQLite に復元し、`REAL` として読んだ値を、`FLOAT` は 32 ビットに戻して、`DOUBLE` はそのままビット単位で比べる（SQLite は `FLOAT` の値も 8 バイトの `double` で持つ）。
  - 一致したもの: `FLOAT` の最大値、`DOUBLE` の最大値、最小の正規化数、`2^24` 前後、`9007199254740993`、サブノーマル数（`FLOAT` も `DOUBLE` も）。B-059 の最短表記が、そのまま SQLite でも通る。
  - `-0` が戻らない原因は、リテラルではなく保存にある。`sqlite3` で、`select atan2(0.0, -0.0)` は `pi`（式の中の `-0.0` は本物の `-0`。`1.0/x` は SQLite では `NULL` になるので、`-0` は `atan2(0.0, x)` で見分けた）。一方、`create table t(a REAL)` に `-0`、`-0.0`、`'-0'`、`-0e0`、`'-0.0'`、`-0.0e0` のどれを入れても、読み出すと `atan2(0.0, a)` は `0.0` で `+0` になる。SQLite は `REAL` 親和性の列に入れた整数値の `double` を整数として保存するため、符号が落ちる。`BLOB` 親和性や型なしの列に入れると、`-0.0` は保たれる（`atan2(0.0, b)` が `pi`）。bare な `-0` は式の段階で整数 `0` なので、そもそも `+0` になる。
  - 直せない理由: 項目の前提は「直す場合は `internal/sqlvalue/sqlite.go` だけを変える」だが、リテラルをどう書いても `REAL` 列は `-0` を保てない。直すなら列の型の変更（`internal/writer/sqlite.go`）になり、他の値の扱いも変わる。型は変えず、**警告を出す**ことにした（「黙って落とさない」）: SQLite 向けの行の書き出しが、`FLOAT` / `DOUBLE` の列ごとに `-0` の個数を数え、表の最後に列ごとに 1 件の警告（`table` 属性つき。`column `d` holds 3 values of -0, which SQLite stores as 0 ...`）を出す。個数は値だけで決まるので決定的で、値そのものはログに出さない。`RowWriter` が `writer.Warner` を実装すると、`dump.writeTable` が `Close` の後に出す。列の `DEFAULT -0` は警告の対象にしていない。
  - 確認していないこと: SQLite 3.46.1 より古い版での `-0` の保存、`STRICT` テーブル（出力は使わない）。
- 【確認済み】文字列キーの `ORDER BY CAST(col AS BINARY)` は filesort になるが、影響は小さい（B-018。確認日: 2026-11-12。`mysql:8.4`（8.4.x）で 10 万行と 100 万行、`mysql:8.0` で 10 万行）。コードは変えていない。
  - 方法: `task sample:big ROWSIZE=short` の `sample_big.str_short`（`k CHAR(32)` の主キー。行番号の MD5）と `int_short`（`BIGINT` の主キー）。`SELECT k, a, b FROM ... ORDER BY ...` を `mysql --quick` で全行読み、3 回の中央値を取った（`docker exec` を含む壁時計。クライアントとサーバーは同じホスト）。`EXPLAIN` と `Sort_*` のステータスは同じセッションで取った。`mysqldance` 全体の時間は、`int_short` と `str_short` を別々の DB に分けて 3 回ずつ測った。
  - `EXPLAIN`: `ORDER BY CAST(k AS BINARY)` は `type=ALL`、`key=NULL`、`Extra=Using filesort`。素の `ORDER BY k` は `type=index`、`key=PRIMARY`、`Extra` なし。
  - 所要時間（`SELECT` の全行読み、秒）:

    | 問い合わせ | 8.4 / 10 万行 | 8.4 / 100 万行 | 8.0 / 10 万行 |
    |---|---|---|---|
    | 整数キー `ORDER BY id`（`index`） | 0.07 | 0.31 | 0.06 |
    | 文字列キー `ORDER BY k`（`index`。照合順序の順なので**使えない**。比較用） | 0.09 | 0.55 | 0.08 |
    | 文字列キー `ORDER BY CAST(k AS BINARY)`（**現在**。filesort） | 0.11 | 0.71 | 0.12 |
    | 文字列キー `ORDER BY k COLLATE utf8mb4_bin`（filesort） | 0.10 | 0.73 | 0.11 |
    | 列が `utf8mb4_0900_bin` で `ORDER BY k`（`index`） | 0.08 | 0.51 | 0.09 |

    filesort の増分は、100 万行で 0.16〜0.2 秒（約 30%）。`Sort_merge_passes` は 10 万行で 7、100 万行で 66（既定の `sort_buffer_size`。`Created_tmp_disk_tables` は 0）。ディスクとメモリの使用量は測っていない。`mysqldance` 全体は、100 万行（`short`）で整数キー 0.57 秒、文字列キー 1.03 秒（行の中身も違うので、差の全部が `ORDER BY` ではない）。
  - 注意（filesort は最初の行が出るのが遅い）: 並べ替えが終わるまで 1 行も返らない。`--read-timeout`（0 以外）を設定すると、巨大な文字列キーの表で並べ替えの間に切れうる（README の `--read-timeout` の記述にある）。この点は測っていない。
  - 代替案: (1) `COLLATE utf8mb4_bin` で並べる: 列の照合順序と違うのでインデックスが使えず、改善しない。(2) 列がもともとバイト順の **NO PAD** の照合順序（`utf8mb4_0900_bin`、`binary` / `varbinary`）なら、`CAST` を省くとインデックスで返る。**PAD SPACE の `*_bin`（`utf8mb4_bin`、`latin1_bin` など）は不可**: 8.4 で `'a'`、`'a\t'`、`'a!'` を `utf8mb4_bin` で並べると `61`、`6109`、`6121` ではなく `6109`、`61`、`6121` になる（末尾を空白で埋めて比べるため）。決定性（バイト順）を壊すので、省いてよいのは NO PAD のものだけ。(3) 影響が小さく、効くのは NO PAD の `_bin` の列だけなので、入れない。必要になったら、列の照合順序の判定を足す別項目にする。
  - 確認していないこと: 5.7 / 5.6 / MariaDB、複数列の文字列キー、`utf8mb4` 以外の文字セット、行が大きい表（`large`）、サーバーの `sort_buffer_size` を変えたとき、ディスクとメモリの使用量。
- 【確認済み】テーブルごとの問い合わせを減らした（B-019。確認日: 2026-11-13。`mysql:8.0`、`mysql:8.4`、`mariadb:10.11`）。
  - `listTables`（`information_schema.TABLES`）は、DB ごとに 1 回だけ読む（`Snapshot` が結果を持ち、`Use` で捨てる）。`Tables` / `Views` / `Defs` が共有する。以前は `Tables` と `Views` と `Defs` が 1 回ずつ読んでいた。
  - 列の型名（`sqlvalue.Column.TypeName`）は、以前はテーブルごとに `SELECT 列 FROM 表 LIMIT 0` を実行してドライバの `DatabaseTypeName` を取っていた。今は、すでに読んでいる `information_schema.COLUMNS` の `DATA_TYPE` / `COLUMN_TYPE` から同じ名前に写像する（`catalogTypeNames`）。1 テーブルあたりの問い合わせは、`SHOW CREATE TABLE` の 1 回だけになる（`TestListTablesIsReadOnce`。`Questions` で数えた）。
  - 写像の要点（`TestTableInfoColumnTypes` が全型の列を持つ表で、ドライバの名前と列ごとに比べる）:
    - `UNSIGNED` の接頭辞が付くのは整数の型（`TINYINT` 〜 `BIGINT`）だけ。`DECIMAL` / `FLOAT` / `DOUBLE` は `UNSIGNED` でも接頭辞なし。`COLUMN_TYPE` に `unsigned` があるかで決める（`ZEROFILL` は `unsigned` を含む）。
    - `TINYTEXT` / `TEXT` / `MEDIUMTEXT` / `LONGTEXT` は、すべて `TEXT`。`TINYBLOB` 〜 `LONGBLOB` はすべて `BLOB`。サーバーは 4 つの大きさに 1 つのプロトコル型（BLOB）を送り、ドライバは大きさを区別できないため。
    - 空間型（`POINT` など 9 種）はすべて `GEOMETRY`。MariaDB の `JSON` は `DATA_TYPE` が `longtext` なので `TEXT`（ドライバの名前と一致）。
  - 置き換えられない型: 写像にない `DATA_TYPE`（MariaDB の `UUID`、`INET6`、MySQL 9 の `VECTOR` など）は、写像を推測せず、その表だけ従来の `LIMIT 0` に戻る（1 列でも写像にないと、その表の全列をサーバーから取る）。そのため、こうした型を持つ表は問い合わせが 1 回多い。理由: ドライバの名前は型ごとのプロトコル上の型と文字セットで決まり、`information_schema` から機械的に導けない型は、ずれると `sqlvalue.Literal` の分岐（数値 / 16 進 / 引用）が黙って変わり、出力が壊れるため。
  - 確認していないこと: 5.7 / 5.6 / MariaDB 11.4 での写像の一致（5.7 / 5.6 の `DATA_TYPE` は 8.x と同じ表記のはずだが、実機では未確認）、`information_schema` が遅い大きなスキーマでの時間の差（往復の回数は測ったが、秒数は測っていない）。
- 【確認済み】別の DB を参照するビューの復元（B-023。確認日: 2026-11-13。`mysql:8.0`、`mysql:8.4`、`mariadb:10.11`、`mariadb:11.4`、`mysql:5.7.44`。5.6 は 5.7 と同じ経路だが未実行）。
  - 失敗する: DB `d` のビューが DB `d2` のテーブルを読み、`d2` のファイルが `d` のファイルより後に来る（`d.00-schema.sql` が先）と、`d.00-schema.sql` の `CREATE VIEW` が `Error 1049: Unknown database 'd2'` で失敗する（8.0 で確認。`TestViewReadingAnotherDatabase`）。参照先が先に来る名前なら、ファイル名順の復元でそのまま通る。ファイル名の順は DB 名の（エスケープ後の）辞書順で、`mysqldance` に DB 間の順序を決める手段はない。
  - 【決定】復元の順は変えず、`--target mysql` で、別の DB を読むビューごとに `WARN` を出す（`view `v` reads database `d2`: ...`）。参照先がファイル名順で先か後かは判定せず、常に出す（復元先に何があるかは `mysqldance` には分からず、先の場合に出さないだけの判定を持つと、`d2` が出力に含まれない場合と区別がつかないため）。README の「Limitations」に書いた。`--target sqlite` / `postgres` はビューを出力しないので、従来の「ビューは出力しない」警告のままにする。
  - 参照先の取得: 8.0.13 以降は `VIEW_TABLE_USAGE` の `TABLE_SCHEMA` が対象 DB でない行（システムスキーマ `mysql` / `sys` / `information_schema` / `performance_schema` は除く）。MariaDB / 5.7 / 5.6 は `VIEW_DEFINITION` に `` `db`.` `` が現れるかを、`information_schema.SCHEMATA` の DB 名ごとに大文字小文字を区別せずに探す（文字列リテラルの中や、DB 名と同じ別名でも一致するが、警告が増えるだけ）。
  - 確認していないこと: 5.6、参照先の DB がダンプに含まれず復元先にもない場合の運用。
- 【差異あり】TiDB と MySQL の差異（B-070。確認日: 2026-11-16。`pingcap/tidb:v8.5.7`（`VERSION()` は `8.0.11-TiDB-v8.5.7`。単体の `unistore` 構成）を、比較用の `mysql:8.4`（8.4.13）と並べて確認した。arm64 の Docker で、イメージは `linux/arm64` のまま動いた）。コードは変えていない。結論: **現在のバイナリは TiDB で動かない。`dialect` に TiDB 用を足せば、読み出しも、MySQL 8.4 の出力の復元も通る。ただし `FLUSH TABLES WITH READ LOCK` が使えず、CHECK・降順・`INVISIBLE` などを黙って捨てる**。
  - 注意（イメージ）: `pingcap/tidb:latest` は v7.5.1 のままで古い。`v8.5.7` のようにタグを固定する（B-077 のタスクも固定する）。日付つきのタグ（`v8.5.7-20261103-...`）もある。TiDB は `docker run -p <port>:4000` だけで起動し、`root` は空パスワードで入れる。
  - 方法: B-037 / B-039 と同じ流れ。同じ DB（生成列 `VIRTUAL` / `STORED`、式の既定値、`CURRENT_TIMESTAMP(6)`、JSON、`BIT`、空を含む `BLOB`、`DECIMAL`、`FLOAT`、`DATETIME(3)`、`YEAR`、`ENUM` / `SET`、外部キー、降順・接頭辞インデックス、CHECK、MyISAM、2 段のビュー、改行・引用符・日本語・4 バイト文字を含む文字列）を両方に作り、`dialect` の全クエリと `SHOW CREATE` を比べた。`INVISIBLE` 列は TiDB で作れないので、TiDB 側の DB からは外した（下）。式の既定値は `UPPER('abc')` が TiDB で拒否される（`Error 3770: ... contains a disallowed function`）ので、`REPLACE(UPPER(UUID()),'-','')` にした。Docker デーモンが別ホストで、手元から TiDB のポートに届かなかったため、`mysql:8.4` のコンテナに `mysqldance` を入れ、`host.docker.internal` 経由でつないだ。`dialectFor` の変更を入れた一時的なバイナリ（`go build -overlay`。リポジトリには入れていない）で、読み出しと `--target sqlite` / `postgres` を確かめた。
  - 現状の挙動（確認済み）: 認証と接続は通る。`dialectFor` は `8.0.11-TiDB-v8.5.7` を主版 8 とみなして `mysql8` にし、拒否しない。その直後に `SET SESSION show_create_table_verbosity = 0` が `Error 1193: Unknown system variable` で失敗して終わる（MariaDB と同じ。`dialectFor` の前）。`sql_mode`、`sql_quote_show_create`、`time_zone`、`NAMES`、`TRANSACTION ISOLATION LEVEL REPEATABLE READ` は通る。
  - `dialect` のクエリ: `VIEW_TABLE_USAGE` だけが使えない（`Error 1146: Table 'information_schema.VIEW_TABLE_USAGE' doesn't exist`）。残りの 7 つは、そのままの SQL で動き、列の形も同じ。代替の `VIEWS.VIEW_DEFINITION` は `` `probe`.`p` `` のようにスキーマで修飾して出し、`viewDefinitions` で 2 段のビュー（`v2` → `v1` → `p`）の依存が取れた。`SCHEMATA` には `INFORMATION_SCHEMA`（大文字）、`METRICS_SCHEMA`、`test` があり、`METRICS_SCHEMA` は `systemSchemas` にない（ビューが読む場合の警告に影響する）。
  - 同じ SQL でも**意味が違うもの**（`dialect` の SQL を直しても足りない）:
    - `EXTRA`: `CURRENT_TIMESTAMP(6)` の既定値には `DEFAULT_GENERATED` が付かない（MySQL 8.4 は付く）。`COLUMN_DEFAULT` は `CURRENT_TIMESTAMP(6)` の文字列。5.7 と同じなので、今の `mysqlColumnDefault` のままでは、式を文字列として扱い、`--target sqlite` が固定の文字列の既定値になる（5.7 の節と同じ誤り）。`DATA_TYPE` を見る 5.7 の方式（`mysql57ColumnDefault`）を足せば直る（一時的なバイナリで、`DEFAULT CURRENT_TIMESTAMP` になることを確認した）。括弧つきの式の既定値は `DEFAULT_GENERATED` が付く。
    - `COLUMN_DEFAULT` の式の表記: TiDB は `replace(upper(uuid()), _utf8mb4'-', _utf8mb4'')`（引用符はそのまま。MySQL は `\'` でエスケープ）。
    - `COLUMN_TYPE`: `year(4)`（MySQL 8.4 は `year`）。整数に表示幅は付かない。
    - ビューの列: `IS_NULLABLE` はすべて `YES`、`COLUMN_DEFAULT` は `NULL`（MySQL は元の列に従う）。
    - `TABLES`: MyISAM のテーブルも `ENGINE = InnoDB`（TiDB はエンジンを無視する）。`TABLE_ROWS` は統計が更新されるまで 0 のことがある。`STATISTICS.COLLATION` は降順のインデックスでも `A`（降順を無視する）。
    - `TABLE_CONSTRAINTS` に CHECK は出ない（`defChecks` は 0 行）。
  - TiDB が**黙って捨てるもの**（エラーにならない）: CHECK（`tidb_enable_check_constraint` は既定で `OFF`。`CHECK (n >= 0)` の列に `-5` が入った）、インデックスの `DESC`（`SHOW CREATE TABLE` にも出ない）、`ENGINE=MyISAM`（InnoDB になる）。CHECK 制約の出力（B-147 / B-148）や降順は、TiDB を読み出し元にしたとき、元から落ちている。
  - TiDB が**受け付けないもの**: `INVISIBLE` 列（`Error 1064`。`/*!80023 INVISIBLE */` のコメントの中でも構文エラーになる）、`UPPER('abc')` のような式の既定値の一部（`Error 3770`）。
  - `SHOW CREATE` の書式（`--target mysql`）: 主キーに `/*T![clustered_index] CLUSTERED */` が付く（MySQL では普通のコメントなので復元できる）。既定の照合順序は `utf8mb4_bin`（表の `COLLATE=` と、`SHOW CREATE DATABASE` に `COLLATE` は出ない）。生成列の式は二重括弧にならない（`(` `` `n` + 1 `` `)`）。`blob DEFAULT NULL`（MySQL は `blob`）。`DEFAULT '0'` などは同じ。`AUTO_INCREMENT=` は 2 行しかない表で `30001` と出た（`SHOW CREATE TABLE` の直接の結果。TiDB が ID を先に確保するためと考えられるが、原因は調べていない。`mysqldance` の出力には現れなかった）。ビュー: `CREATE VIEW` に列名のリスト `` (`id`, `name`) `` が付き、本文は大文字の `SELECT ... FROM `` `probe`.`p` ``（DB 名つき）で、DB 名を変えて復元するとビューが壊れる。データファイルは、TiDB と MySQL 8.4 で、非決定的な既定値（時刻、`UUID()`）を除き**同じ**だった。
  - 一貫性（確認済み）: `START TRANSACTION WITH CONSISTENT SNAPSHOT` は通り、並行して別の接続が行を足しても、開始後の読み出しには見えなかった（トランザクションの中で 2 行のまま、`ROLLBACK` のあとで 3 行）。`FLUSH TABLES WITH READ LOCK` は**使えない**（`Error 1105: FLUSH TABLES WITH READ LOCK is not supported. Please use @@tidb_snapshot`）。非 InnoDB のテーブルが無ければ（TiDB は MyISAM を InnoDB にするので常にそう）、`--jobs 1` ではロックを取らずに通る（`global_lock=false`）。`--jobs 2` 以上は、常にロックを取るので `FLUSH TABLES WITH READ LOCK ...: Error 1105` で失敗する。代替の `@@tidb_snapshot`（接続ごとに同じ時点を指定する）は試していない。
  - `--target sqlite` / `postgres`（一時的なバイナリで確認）: どちらも通り、行数も同じ（5 行）。生成列、式の既定値、接頭辞キーは MySQL のときと同じ警告で、落とす。**ビューは出力されない**: 警告は `view `v1` is not output: its definition is not a CREATE VIEW statement this tool understands`。TiDB の `CREATE VIEW` が列名のリスト（`` `v1` (`id`, `name`) AS ``）を持つ書式のためと考えられる（解析の関数までは読んでいない）。警告は出る（黙って落とさない）。
  - 往復（確認済み）: (1) TiDB の出力（`--target mysql`）を新しい 8.4 に流して、エラーなく復元でき、復元後に取り直した**データファイルが、元の TiDB の出力とバイト単位で一致した**（`BIT`、空の `BLOB`、JSON、`DATETIME(3)`、日本語と 4 バイト文字、`NULL`）。ビューも作られた。スキーマは、照合順序が `utf8mb4_bin` のまま、列に `COLLATE utf8mb4_bin` が付く。(2) MySQL 8.4 の出力（`INVISIBLE` 列なし）を TiDB に流して、エラーなく復元でき、データファイルが**一致した**。CHECK と降順は捨てられ、MyISAM は InnoDB になり、ビューは TiDB の書式で作られた。(3) `INVISIBLE` 列を持つ表（`probe.p`）は、TiDB で `CREATE TABLE` が `Error 1064` になり、表がなくなるので、そのあとのデータの `INSERT` も `Table doesn't exist` で失敗し、ビューも失敗する（`--force` で流した場合）。ほかの表（`c`、`m`）は復元できた。(2)(3) とも、`mysql` クライアントで流した（`SET FOREIGN_KEY_CHECKS=0` と `SQL_MODE` の行は TiDB で通った）。
  - 確認していないこと: TiDB v8.5.7 以外（`latest` の v7.5.1 は `VERSION()` と `dialect` の結果の一部しか見ていない）、分散構成（PD と TiKV。`unistore` の単体のみ）、TLS と `mysql_native_password` 以外の認証、`@@tidb_snapshot` による一貫性、`tidb_enable_check_constraint = ON` のときの CHECK、`AUTO_RANDOM` と `SHARD_ROW_ID_BITS` を持つ表、`FLOAT` / `DECIMAL` の読み出し差、大きな表と `--jobs` 2 以上の代替、権限の違い、`lower_case_table_names`、`TIFLASH` のレプリカ、`TABLE_ROWS` が 0 のときの影響（今のコードが `TABLE_ROWS` をどう使うかは読んでいない）。
  - 方針（案）: 対応する場合は **`dialect` に `tidb` を足す**（MariaDB・5.7 と同じ）。具体的には、(1) `dialectFor` が `TiDB` を含む版を `tidb` にする（`mysql8` より先に判定する）、(2) セッション設定から `show_create_table_verbosity` を外す、(3) ビュー依存は `viewDefinitions`、(4) 既定値の式の判定は 5.7 の方式（`DATA_TYPE` を見て `CURRENT_TIMESTAMP` を式にし、括弧つきの式は `DEFAULT_GENERATED`）、(5) `FLUSH TABLES WITH READ LOCK` が使えないので、ロックを取らず `START TRANSACTION WITH CONSISTENT SNAPSHOT` だけにし、`--jobs` 2 以上は、`@@tidb_snapshot` を使う方式を決めるまで拒否する（今は失敗するが、メッセージを TiDB 向けにする）、(6) CHECK・降順が落ちていることは README の注意に書く（TiDB が捨てるので出力側ではどうにもならない）、(7) 出力の書式の差（`/*T![clustered_index] CLUSTERED */`、`utf8mb4_bin`、ビューの書式）は MariaDB と同じく**そのまま出す**。ビューの出力（`--target sqlite` / `postgres` と、ビューの `CREATE VIEW` の解析）の TiDB 対応は別にする。テストの確認は `v8.5.7` だけにし、専用のタスクで（`task test:integration` の既定には含めない）。詳細は B-149。
- 【確認済み】`--target postgres` の出力を CockroachDB に復元できること（B-071。確認日: 2026-11-16。`cockroachdb/cockroach:latest`（v26.4.0。`linux/arm64`）を `start-single-node --insecure` で起動し、出力は `mysql:8.4`（8.4.13）から取った）。コードは変えていない。結論: **構文で通らないものはなかった。行数も値も MySQL と一致した。差は型の見え方と、PostgreSQL 固有のカタログ・構文を使うテストの確認だけ**。
  - 方法: `postgresFixture`（`internal/dump/postgres_test.go`）と同じ DB を MySQL 8.4 に作り、`--target postgres` で出して、ファイル名順に `cockroach sql -f` で 1 ファイルずつ（1 セッションずつ）流した。値は MySQL と CockroachDB で同じ問い合わせを流して比べ、文字列と JSON は 16 進（`HEX` と `encode(convert_to(..., 'UTF8'), 'hex')`）でバイト単位で比べた（`::bytea` へのキャストはバックスラッシュを解釈するので比べ方に使えない）。Docker デーモンが別ホストなので、バイナリは `mysql:8.4` のコンテナに入れ、出力は `docker cp` で CockroachDB のコンテナに移した。続けて、`MYSQLDANCE_TEST_PG_DSN=postgres://root@host.docker.internal:<port>/defaultdb?sslmode=disable` で `go test -run Postgres ./internal/dump` を新しい CockroachDB に向けて流した。
  - 復元（確認済み）: スキーマ、6 つのデータファイル、制約のファイルがすべてエラーなしで通った。`SET client_encoding` / `standard_conforming_strings` / `TimeZone` / `search_path`、`CREATE SCHEMA`、`bit(64)`、`interval(3)`、`timestamp(3) DEFAULT CURRENT_TIMESTAMP`、`E'...'` の文字列、`B'...'`、`'\x...'`、降順つきのインデックス、`ON DELETE CASCADE` の外部キー、ビュー（`CREATE VIEW "v" AS ...`）。インデックスのバックフィルのたびに `NOTICE: waiting for job(s) to complete` が出るが、エラーではない。
  - 行数と値（確認済み）: `parent` 2、`child` 3、`flags` 3、`nokey` 4（重複行を含む）、`gen` 2、`empty_t` 0 行。`BIT`、`BLOB`（空を含む）、`DECIMAL`、`DOUBLE`、`DATETIME(3)`、`TIMESTAMP`、`TIME(3)`（負の値を含む）、`ENUM` / `SET`、`YEAR`、`NULL`、日本語と 4 バイト文字、改行・引用符・バックスラッシュを含む文字列が、MySQL と一致した。復元後も、重複した UNIQUE と、親のない外部キーは拒否され、親の削除は子に連鎖した。
  - `go test -run Postgres` の結果: `TestPostgresCrossDatabaseOutputDoesNotDependOnTheOrderOfDatabases`、`TestPostgresDeterministicAndMinimalDiff`、`TestPostgresThenMySQLDumpRemovesTheConstraintsFile`、`TestPostgresRefusesValuesItCannotHold`、`TestPostgresBooleanRuleOnThisServer` が通った。ほかの 7 つ（`ForeignKeysBetweenDatabases`、`ForeignKeyIntoADatabaseThatWasNotDumped`、`RoundTrip`、`Views`、`LongForeignKeyName`、`LongIndexNames`、`SplitsLargeTable`）は、**復元と値の比較は通って**、次のテスト側の理由だけで失敗した。(1) 後片付けの `DROP DATABASE ... WITH (FORCE)` が CockroachDB の構文エラー（全テストに共通）。(2) `RoundTrip` が、`information_schema.columns.data_type` に `integer` を期待する。CockroachDB は `integer` を 64 ビットにし、`bigint` と報告する（`su` の `integer` も `bigint`）。(3) `RoundTrip` が、`pg_constraint.confdeltype` に主キーで `" "` を期待する。CockroachDB は `NULL`。(4) 前の実行で後片付けに失敗した DB が残ると、`pg_constraint` がクラスタ全体を見るため、`ForeignKeysBetweenDatabases` が他の DB の外部キーを拾う（新しいサーバーでは (1) だけで失敗する）。
  - 差（出力の側で直すものはない）: `integer` と `smallint` 以外の整数は PostgreSQL と同じだが、**`integer` は 64 ビットで、`int4` の範囲を守らない**（`3000000000` が入った。`smallint` は `integer out of range for type int2` で拒否する）。MySQL の `INT` の範囲に収まる値しか来ないので、MySQL からの復元では影響しない。`json` は `jsonb` になり、キーの順と重複するキーが正規化される（`{"b": 1, "a": 2, "a": 3}` は `{"a": 3, "b": 1}`。MySQL の JSON も正規化するので、値は一致した）。主キーのない表（`nokey`）は、隠し列 `rowid` を持つ（`SELECT *` と、列を指定しない `INSERT` には出ない）。`varchar(3)` に 4 文字、`bit(5)` に 6 ビットは、どちらも拒否する（PostgreSQL と同じ）。
  - 確認していないこと: CockroachDB v26.4.0 以外（古い安定版を含む）、複数ノード、TLS とパスワード認証（`--insecure` の単体のみ）、`CockroachDB Cloud`、Serverless、`TRUNCATE` なしの再実行（既存のスキーマに流すと失敗するのは PostgreSQL と同じ）、行数の多い表（10 万行以上）の取り込みの速さ、`--rows-per-file` で分けたファイルを CockroachDB に流すこと（`TestPostgresSplitsLargeTable` は復元まで通ったが、後片付けで失敗した）、ビューの変換が通る範囲（`TestPostgresViews` が復元まで通った以外）、`SERIAL` や `unique_rowid()` を使う表、CockroachDB 固有のスキーマ変更の同時実行の制限。
  - 方針（案）: **対応する場合も、writer は変えない**（`--target postgres` をそのまま使う）。足すのは、(1) 専用の統合テストのタスクで、CockroachDB で読み替えられる確認だけを通す、(2) README の Compatibility の CockroachDB を、テストの結果に合わせる、の 2 つだけ。`integer` が 64 ビットになる差は、README の注意に書くか、書かないかを決める（復元には影響しない）。MySQL を読み出し元にする CockroachDB は対象外（MySQL プロトコルを話さない）。詳細は B-150。
  - 結果（B-150。`task test:integration:cockroach`）: 上の方針のとおり、writer は変えず、テストとタスクと README だけを足した。`go test -run Postgres` は CockroachDB v26.4.0 で通る。読み替えたのは、(1) 後片付けを `DROP DATABASE ... CASCADE` に、(2) `data_type` の `integer` を `bigint` に、(3) `confdeltype` の `" "` を `NULL` に、(4) B-148 で足した CHECK の違反を、エラー文でなく SQLSTATE `23514` で判定（PostgreSQL でも同じ）。skip したのは、`float4send` / `float8send` を使う `TestPostgresFloatDoubleRoundTrip` と `TestPostgresFloatNegativeZeroDefault`（CockroachDB に関数が無い。`unimplemented`）。`TestPostgresSchemaNameForReservedDatabase` は、引用符つきの名前を `::regnamespace` に渡す外部キーの読み戻しだけ飛ばす（CockroachDB は `namespace '"x"' does not exist`）。(4) の「残った DB を拾う」は、後片付けが効くので起きない。
- 【確認済み】MariaDB の統合テスト（`task test:integration:mariadb`）で失敗する 6 件の原因（B-151。確認日: 2026-11-16。`mariadb:10.11`（10.11.19）と `mariadb:11.4`（11.4.13）。コードもテストも変えていない）。結論: **6 件とも、テストの前提が MySQL のままの誤りで、実装の誤りではなかった。ただし、調べる途中で、6 件とは別に、実装の誤りを 1 件見つけた**（下の (7)）。
  - 再現: `origin/main`（B-144 の変更を含まない）で、10.11 と 11.4 のどちらも、`TestTriggersRoundTrip`（`internal/dump`）、`TestLockTimeout`（`jobs=1` と `jobs=2`）、`TestParallelSnapshotAlignedByGlobalLock`、`TestParallelSnapshotLockWaitsForRunningStatement`、`TestRoutinesKeepSQLMode`、`TestTriggers`（`internal/source`）の 6 件が失敗した。B-144 の変更とは関係がない。タスクは最初の失敗で止まるので、11.4 は同じコンテナ設定で 6 件だけ流した。
  - (1) `TestTriggers`、(2) `TestTriggersRoundTrip` — **テストの前提の誤り**。MariaDB は MySQL 5.7 と同じく、`SHOW CREATE TRIGGER` の `SQL Original Statement` に**書かれたとおりの文**を返す（`CREATE DEFINER=`root`@`%` TRIGGER m_del AFTER ...`。名前は引用符なし）。テストは、名前が `` ` `` で囲まれていることを、5.7 以外（`isMySQL57` が偽）では期待する。(2) は、名前の正規表現を引用符つきでも無しでも受けるようにするだけで、11.4 で、復元後の定義の比較まで通った（一時的な変更で確認し、戻した）。
  - (3) `TestLockTimeout`、(4) `TestParallelSnapshotLockWaitsForRunningStatement` — **テストの前提の誤り**。どちらも「実行中の `SELECT ... SLEEP(n)` があると `FLUSH TABLES WITH READ LOCK` が待たされる」と仮定する。MariaDB は、実行中の `SELECT` を待たない（`SELECT id, SLEEP(6)` の実行中に 75〜101 ms で通った。MyISAM でも InnoDB でも、10.11 でも 11.4 でも）。**書き込みの文は待つ**（`UPDATE ... WHERE SLEEP(6) = 0` で 5.0〜5.1 秒。MyISAM でも InnoDB でも）。読むだけの文はデータを変えないので、ダンプの一貫性は損なわれない。`--lock-timeout` を MariaDB で確かめるには、待たせる文を `UPDATE` に変える必要がある。
  - (5) `TestParallelSnapshotAlignedByGlobalLock` — **テストの前提の誤り**。ロックの後ろで待つ書き込みの `information_schema.PROCESSLIST.STATE` が、MySQL は `Waiting for global read lock`、MariaDB は `Waiting for backup lock`（10.11 と 11.4 の両方）。`STATE` の条件を両方受けるようにするだけで、10.11 と 11.4 の両方で、テスト全体（4 つのスナップショットの行数、UNLOCK 後の MyISAM と InnoDB の差）が通った（一時的な変更で確認し、戻した）。
  - (6) `TestRoutinesKeepSQLMode` — **テストの前提の誤り**。`ANSI_QUOTES` の下で `CREATE FUNCTION f() ... RETURN "x"` を作る準備が、MariaDB では `Error 1327 (42000): Undeclared variable: x` で失敗する（`"x"` を識別子として解釈し、関数の本体の中で、宣言のない変数と見なす。MySQL は作成時には調べない）。`RETURN 'x'` にすると作れ、`information_schema.ROUTINES.SQL_MODE` は `ANSI_QUOTES` になった。`Routines` の読み出しそのものは、この準備では実行されないので、MariaDB では確かめていない。
  - 【B-152 で直した（確認日: 2026-11-16）】(7) は、`internal/schemafile` の `StripTriggerDB` が、見出し（`CREATE TRIGGER 名前 BEFORE|AFTER 事象 ON 表 FOR EACH ROW`）だけを読み、トリガー名と表名の DB 名の修飾を取り除くことで直した。本体は変えない。読めない見出し（`IF NOT EXISTS`、`OR REPLACE`、`a.b.c` の形など）と、ダンプ中の DB と違う修飾はエラーにする。`dialect` では分けない。統合テスト `TestTriggersCreatedWithDatabaseNameRestoreUnderAnotherName` は、修正を外すと 10.11 / 11.4 / 5.7.44 で失敗し、修正すると 10.11 / 11.4 / 5.7.44 / 8.0 / 8.4 で通る（別の DB 名に復元して、トリガーの定義が一致し、元の DB のトリガーが変わらないことまで確かめた）。**MySQL 5.7.44 も MariaDB と同じく、修飾つきで返す**（修正を外した出力に `db.` が残った）。8.0 / 8.4 の出力は変わらない（8.x が修飾つきで作ったトリガーを生でどう返すかは見ていない。テストは修正後の出力だけを確かめる）。以下は、見つけた時点の記録。
  - (7) **実装の誤り（別に積む）**: MariaDB は、DB 名つきで作ったトリガー（`CREATE TRIGGER qexp.trg BEFORE INSERT ON qexp.t ...`）の文も、書かれたとおりに返す。ダンプは `SHOW CREATE TRIGGER` の文から `DEFINER` だけを取るので、出力に `CREATE TRIGGER qexp.trg BEFORE INSERT ON qexp.t FOR EACH ROW SET NEW.v = 1` が残った（10.11 と 11.4 の両方で、`qexp.20-triggers.sql` を確認した）。DB 名を変えて復元できない（`TestTriggers` の「ダンプの DB の名前を含めない」に反する）。復元は試していない。MySQL 5.7 も「書かれたとおり」なので同じと考えられるが、試していない。ルーチンは、MariaDB が `` CREATE DEFINER=`root`@`%` FUNCTION `fn`() `` の形に直して返すので、影響がない（`qexp.fn` で確認した）。
  - README: Compatibility の MariaDB の行は、変えない。表の「Tested」はテーブルとデータの復元（`--target mysql` / `sqlite` / `postgres`）についてで、今回失敗したのはトリガー・ルーチン・ロックのテストの前提だった。ルーチンとイベントを MariaDB で確かめていないことは、README に既にある。
  - 確認していないこと: 10.11 / 11.4 以外の MariaDB、(7) の復元（別の DB 名への復元）、MySQL 5.7 での (7)、(6) の `Routines` の読み出し。
- 【確認済み】`--target postgres` と `--target sqlite` の出力を DuckDB に復元できるか（B-072。確認日: 2026-11-16。DuckDB は PyPI の `duckdb` 2.0.0（`select version()` は `v2.0.0`。`uv run --with duckdb` で入れた最新の安定版）。出力は `mysql:8.4`（8.4.13）から取った）。コードは変えていない。結論: **どちらの出力も、そのままでは通らない。`--target postgres` は、`bytea` が黙って別の値になる**。通らない構文を手で直せば、行数も値も MySQL と一致した（`bytea` を除く）。
  - 方法: `postgresFixture`（`internal/dump/postgres_test.go`）と同じ DB を MySQL 8.4 に作り、`--target postgres` と `--target sqlite` で出して、ファイル名順に、Python の API で DuckDB のファイルの DB に 1 文ずつ流した（DuckDB の CLI は使っていない）。文の区切りは、行末の `;`（どちらの writer も文字列中の改行をエスケープするので、行末の `;` は文の終わり）。値は、MySQL と DuckDB で同じ問い合わせを流し、`BLOB` と文字列は `HEX` で、`TIME` は μ 秒の整数でバイト単位に比べた。調べるためのスクリプトは、リポジトリに入れていない。
  - `--target postgres` が通らないもの（確認済み）: (1) `SET client_encoding = 'UTF8'`（`unrecognized configuration parameter`）と `SET standard_conforming_strings = on`（構文エラー）。**全ファイルの先頭にある**ので、全ファイルが最初の 2 文で失敗する（`SET TimeZone` と `SET search_path` は通る）。(2) `interval(3)`（構文エラー）と `timestamptz(0)`（`Type "timestamptz" does not take any type parameters`）。`timestamp(3)`、`numeric(p,s)`、`bit(n)`、`json`、`double precision` は通る。`child` の `CREATE TABLE` が通らないので、`child` のインデックスとデータとビュー `v` も連鎖して失敗する。(3) 外部キー: `ALTER TABLE ... ADD CONSTRAINT ... FOREIGN KEY` は `No support for adding FOREIGN_KEY constraints with ALTER TABLE`、`ON DELETE CASCADE` は `FOREIGN KEY constraints cannot use CASCADE, SET NULL or SET DEFAULT`（`CREATE TABLE` の中の外部キーは、`NO ACTION` と `RESTRICT` だけ通る。`ON DELETE NO ACTION` を `ALTER TABLE` で付けても同じ）。**制約のファイル（`90-constraints.sql`）の目的が果たせない**。(4) 空の `bytea`: `'\x'` は `Conversion Error: Invalid hex escape code ... unterminated escape code at end of blob`。
  - **`--target postgres` で黙って値が変わるもの（確認済み）**: `bytea` は `'\x00FF41'` と書かれる（PostgreSQL の 16 進形式）。DuckDB は `\xHH` を **1 バイトのエスケープ**として読むので、`'\x00FF41'` は `00` の 1 バイトと、文字 `FF41`（`46 46 34 31`）になり、`HEX` は `0046463431`（MySQL は `00FF41`）。エラーも警告も出ない（`'\xFF'` のように 1 バイトだけなら一致する）。DuckDB で正しい値にするには、`'\x00\xFF\x41'` と 1 バイトずつ書く（`HEX` は `00FF41`）か、`from_hex('00FF41')` / `unhex('00FF41')` を使う。**これは「黙って落とさない」「データの欠落・破損」に当たる**ので、`--target postgres` の出力を、DuckDB に復元する用途で案内してはいけない。
  - `--target postgres` を、上の (1)〜(4) を手で直して流した結果（確認済み）: `SET client_encoding` と `SET standard_conforming_strings` を飛ばし、`interval(3)` を `interval`、`timestamptz(0)` を `timestamptz` にし、外部キーを飛ばし、`'\x'` を `''` にしたところ、44 文がすべて通った。行数は `parent` 2、`child` 3、`flags` 3、`nokey` 4、`gen` 2、`empty_t` 0、ビュー `v` 3 で一致した。値は、`NUMERIC(20,0)`（`18446744073709551615`）、`BIT(64)` / `BIT(5)`、`DOUBLE`、`DATE`（`1000-01-01`）、`TIMESTAMP(3)`、`TIMESTAMPTZ`、`INTERVAL`（`-838:59:59.000` は `-3020399000000` μ 秒で一致）、`JSON`（`null` を含む）、`E'...'` の文字列（改行、`\r\n`、引用符、バックスラッシュ、日本語、4 バイト文字）、`ENUM` / `SET`（`text`）、`YEAR`、`NULL`、`BOOLEAN` が MySQL と一致し、**`bytea` の `00FF41` だけが一致しなかった**（上）。
  - `--target sqlite` が通らないもの（確認済み）: (1) `PRAGMA foreign_keys=OFF`（`unrecognized configuration parameter "foreign_keys"`）。全ファイルの先頭にある。(2) `CREATE TABLE` の中の `FOREIGN KEY ... ON DELETE CASCADE ON UPDATE NO ACTION`（`FOREIGN KEY constraints cannot use CASCADE, SET NULL or SET DEFAULT`）。`child` の `CREATE TABLE` が通らないので、`child` のインデックスとデータとビュー `v` も連鎖して失敗する。(3) 文字列中の改行の `'a'||char(10)||'b'`（`char` は DuckDB では型名なので、`syntax error at or near "||"`。`chr(10)` なら通る）。(4) `INTEGER` は DuckDB では 32 ビット。`iu INT UNSIGNED` の `4294967295` が `Type INT64 with value 4294967295 can't be cast because the value is out of range for the destination type INT32` で失敗する（**エラーになる**。黙って丸めない）。SQLite の `INTEGER` は 64 ビットまで入るので、writer が 32 ビットを超える列を `INTEGER` のままにしている前提が、DuckDB では成り立たない。
  - `--target sqlite` を、上の (1)〜(4) を手で直して流した結果（確認済み）: `PRAGMA` を飛ばし、`FOREIGN KEY` の行を消し、`char(` を `chr(` にし、`iu` を `BIGINT` にしたところ、27 文がすべて通った。行数は上と同じで一致し、値も、`TEXT` に入れた `DECIMAL` と `BIT(64)`、`BLOB`（`X'00FF41'` も `X''` も **一致した**。DuckDB は `X'...'` を `BLOB` の列に入れても値を変えなかった）、日時（文字列）、`REAL`、改行を含む文字列、`NULL` を含めて、**不一致 0 件**だった。
  - 方針（案）: **専用の writer（`--target duckdb`）を足す価値がある**。`--target postgres` をそのまま流用できない主な理由は、`bytea` が黙って壊れること（上）で、利用者の側では防げないため。`--target sqlite` の流用は、(1)〜(4) の 4 点だけで済むが、外部キーの `CASCADE` を落とすと、制約が失われる（DuckDB が `CASCADE` を持たないので、writer では直せない。DuckDB の外部キーは `NO ACTION` / `RESTRICT` だけ）。DuckDB 向けの writer を作るなら、PostgreSQL 向けの writer を基にして、(a) `SET client_encoding` / `standard_conforming_strings` を出さない、(b) `interval(p)` と `timestamptz(p)` の精度を付けない、(c) `bytea` を `'\x00\xFF\x41'`（1 バイトずつ）で書く（空は `''`）、(d) `CASCADE` や `ALTER TABLE` の外部キーは出さず、警告する（黙って落とさない）、の 4 点を変える。DuckDB は列指向の分析用のエンジンで、1 レコード 1 行の `INSERT` は取り込みが遅いと考えられる（速さは測っていない）ので、B-075（CSV / Parquet）の結果も見てから、実装するかを決める。実装は別項目にする（B-155）。
  - 確認していないこと: DuckDB 2.0.0 以外（1.x を含む）、`duckdb` の CLI（Python の API のみ）、MySQL 8.4 以外の読み出し元、固定の fixture に無い型と値（`TIMESTAMP` の範囲の端、ゼロ日付、`NUL` を含む文字列、`SET` / `ENUM` の特殊な値、`FULLTEXT` などのインデックス）、`--rows-per-file` で分けたファイル、10 万行以上の取り込みの速さ、外部キーを持つ表の制約の挙動（外部キーは復元していないので、孤児の行の拒否などは見ていない）、ビューの変換が通る範囲（`v` の 1 つだけ）、DuckDB のファイルに保存して再び開いたときの値、複数の DB を持つ出力（`CREATE SCHEMA` と他のスキーマへの外部キー）。
- 【確認済み】ClickHouse に、MySQL の型と値を手書きの `CREATE TABLE` / `INSERT` で入れられるか、`--target mysql` の出力を 1 レコード 1 行のまま取り込むと何秒かかるか（B-073。確認日: 2026-11-16。ClickHouse は `clickhouse/clickhouse-server:latest`（`select version()` は 26.10.4.207。`linux/arm64`）を既定の設定で単体起動した。出力と比較の元は `mysql:8.4`（8.4.13））。コードは変えていない。結論: **MySQL の型は全て、下の対応で ClickHouse に入り、値も MySQL と一致した（10 万行を含む）。ただし ClickHouse の `INSERT` は、範囲を超えた整数や知らないエスケープを、エラーにせず別の値で受け取る**ので、writer を作るなら型の幅とリテラルの書き方を、PostgreSQL 向けより厳密に決める必要がある。1 レコード 1 行の `INSERT` を 10 万本流すと約 10 分かかる。
  - 方法: B-072 と同じ fixture（`postgresFixture`）を MySQL 8.4 に作り、ClickHouse の側は `CREATE TABLE` と `INSERT` を手で書いた（`/tmp` の一時ファイル。リポジトリには入れていない）。値は、MySQL と ClickHouse で同じ列を、`BLOB` と文字列は `HEX` で、日時は文字列とエポックからの経過で出し、TSV にしてバイト単位で比べた。範囲外や特殊な書き方は、1 つずつ別の表に入れて、保存された値を見た。10 万行は、後述の表（`big.orders`）を MySQL に作って、本ツールで出した。`clickhouse-client` は `docker exec -i` で流した。
  - **型の対応（案。確認済み）**:

    | MySQL | ClickHouse | 確認したこと |
    | --- | --- | --- |
    | `TINYINT` / `SMALLINT` / `MEDIUMINT` / `INT` / `BIGINT` | `Int8` / `Int16` / `Int32` / `Int32` / `Int64` | `Int8`、`Int32`、`Int64` の列で、MySQL と一致。`Int16` の `-32768`、`Int32` の `-8388608` は、入れた値がそのまま戻った（MySQL の列とは比べていない） |
    | 同 `UNSIGNED` | `UInt8` / `UInt16` / `UInt32`（`MEDIUMINT` と `INT`）/ `UInt64` | `UInt64` の `18446744073709551615`、`UInt32` の `4294967295`、`UInt16` の `65535` が一致 |
    | `TINYINT(1)`（`BOOLEAN`） | `Int8`（符号なしは `UInt8`）。**`Bool` にしない** | `Bool` の列に `2` を入れると `true`（`1`）になり、**黙って値が変わる**。PostgreSQL 向けの writer は `TINYINT(1)` を `boolean` にしているが、ClickHouse では同じにしない |
    | `YEAR` | `UInt16` | `0`、`1901`、`2155` が一致 |
    | `BIT(n)` | `UInt8`（n ≤ 8）/ `UInt16` / `UInt32` / `UInt64`（n ≤ 64） | `BIT(64)` の全ビット 1 と `BIT(5)` の `10101`（21）が、整数で一致。**`b'10101'` の書き方は通らない**（エラー） |
    | `DECIMAL(p,s)` | `Decimal(p,s)`（p は 76 まで。MySQL は 65 まで） | `Decimal(65,30)` に 50 桁（整数部 20 桁、小数部 30 桁）の数字を数値のリテラルで入れて、桁が落ちずに戻った。`-0.05`、`0.1` も一致。表示は末尾のゼロを落とす（`1.10` は `1.1`。値は同じ）。**列の小数部より長い数字は、丸めずに切り捨てる**（`1.005` が `1` に）。桁が足りないときはエラー |
    | `FLOAT` / `DOUBLE` | `Float32` / `Float64` | `0.1`、`Float32` の最大値（`3.4028235e38`）、`Float64` の最大値と最小の非正規数（`5e-324`）が、入れた値のまま戻った。`-0e0`（本ツールが負のゼロに出す形）は見ていない。`16777217` を `Float32` に入れると `16777216`（MySQL も同じ丸め） |
    | `CHAR` / `VARCHAR` / `TINYTEXT` … `LONGTEXT` | `String`。**`FixedString` にしない** | `FixedString(5)` に `'ab'` を入れると `6162000000`（NUL で埋める）。MySQL の `CHAR` は埋めない |
    | `ENUM` | `String`（または `LowCardinality(String)`） | `Enum8` は、`''`（MySQL の `ENUM` が持てる、不正な値の `''`）と、知らない値をエラーにする。**`Enum8` にすると、MySQL に入っている値を移せないことがある** |
    | `SET` | `String` | `'x,z'` と `''` が一致 |
    | `JSON` | `String`。**`JSON` 型にしない** | `JSON` 型は、キーを並べ替え、`2.50` を `2.5` にし、`null` の値を落とす。値が `[1, 2]` や数字だけだとエラーになる。`String` なら、MySQL が返した文字列がそのまま入る |
    | `BINARY` / `VARBINARY` / `BLOB` 各種 | `String` | `00FF41`、空、`00` を含む値が一致。ClickHouse の `String` は任意のバイト列を持てる |
    | `GEOMETRY` 各種 | `String` | WKB（SRID の 4 バイトつき）の `HEX` が一致 |
    | `DATE` | `Date32` | `1000-01-01`、`0001-01-01`（`-719162` 日）、`9999-12-31` が MySQL と日数まで一致。この版では 0001〜9999 年が入った |
    | `DATETIME(n)` / `TIMESTAMP(n)` | `DateTime64(n, 'UTC')` | `DATETIME(3)` と `TIMESTAMP`（`DateTime64(0)`）の文字列とエポックの ms が一致。ダンプは UTC なので、時刻帯は `'UTC'` に固定する |
    | `TIME(n)` | `Time64(n)` | `Time64(3)` の `-838:59:59.000`、`838:59:59.000`、`00:00:01.500` が一致。`CAST` で、`Time`（秒まで）は `999:59:59` まで入り、`1000:00:00` は読めなかった。**この版では `enable_time_time64_type` が既定で 1**（古い版は 0 のはずだが、確認していない） |
    | `NULL` を許す列 | `Nullable(型)` | `NULL` と空文字列、`NULL` と `0` の区別は保たれた |

  - **リテラル（`--target mysql` の書き方が、そのまま通るもの・通らないもの。確認済み）**:
    - 通る: `NULL`、整数、小数（`1.10`。数値のリテラルのまま `Decimal` に入る）、`'2024-02-29'` と `'2024-02-29 01:02:03.456'`（日付・日時を文字列で）、`'-838:59:59'`（時間）、`''`、`'\n'`、`'\r'`、`'\\'`、`'\''`、`'\"'`、`'\0'`（NUL）、`''`（引用符の二重化）。バッククォートの識別子（`` ` `` の二重化を含む）、日本語の識別子。
    - **通るが、MySQL と別の値になる（黙って）**: (1) `0x00FF41`（本ツールがバイナリ列に出す形）は**数値**（`65345`）として読まれ、文字列の列には `'65345'` が入る（`3635333435`）。`unhex('00FF41')`、`X'00FF41'`、`'\x00\xFF\x41'` なら `00FF41`。空は `''`。(2) `'\Z'`（本ツールが `0x1A` に出す）は、`\` と `Z` の 2 文字（`5C5A`）になる。MySQL は `0x1A` 1 バイト。(3) 知らないエスケープ（`'\q'`、`'\%'`、`'\_'`）は `\` を残す。MySQL は `'\q'` を `q` にし、`'\%'` と `'\_'` は `\` を残す（後の 2 つは一致）。逆に ClickHouse は `'\x41'` を `A` にするが、MySQL は `x41` にする。本ツールが出すエスケープは `\0` `\n` `\r` `\\` `\'` `\"` `\Z` だけなので、問題になるのは `\Z` だけ。
    - **通らない（エラー）**: `b'10101'`（`BIT`）、先頭の `SET NAMES utf8mb4;`、`SET TIME_ZONE=...;`、`SET SQL_MODE=...;`、`SET FOREIGN_KEY_CHECKS=0;`、`SET UNIQUE_CHECKS=0;`、`USE db;`（クライアントの `--database` で代える）。`ENUM` の `''` を `Enum8` に入れる（上）。
  - **整数の桁あふれが黙って折り返される（確認済み）**: `Int64` の列に `18446744073709551615` を入れると `-1`、`9223372036854775808` は `-9223372036854775808`。`Int8` に `200` は `-56`、`UInt8` に `300` は `44`、`-1` は `255`。エラーも警告も出ない。したがって、`BIGINT UNSIGNED` を `Int64` にしたり、`UNSIGNED` を符号つきにしたりしてはいけない（上の表の幅にする）。
  - **範囲外の日付が黙って別の日付になる（確認済み）**: `Date32` に `'0000-00-00'` を入れると `1900-01-01`、`DateTime64(3)` に `'0000-00-00 00:00:00'` は `2026-01-01 00:00:00.000`（なぜその値になるかは調べていない。他の日に同じになるかも見ていない）。`'10000-01-01'` はエラー。MySQL のゼロ日付（`sql_mode` が許せば入る）は、writer がエラーにする必要がある（PostgreSQL 向けと同じ。「黙って落とさない」）。
  - **キー・生成列・制約・索引の方針（案。確認済み）**:
    - **主キーのあるテーブル**: `ENGINE = MergeTree ORDER BY (主キーの列を順に)`（`PRIMARY KEY (a, b)` だけでも並べ替えキーになる）。MySQL の主キーの列は `NOT NULL` なので、`Nullable` にならない。`MergeTree` は**一意を強制しない**（キーのない表で、同じ行が 2 つとも残ることは確認した。キーのある表で同じキーを 2 回入れる確認はしていない）。
    - **主キーのないテーブル**: `ENGINE = MergeTree ORDER BY tuple()`。**`ORDER BY` を省くのはこの版では通るが、省かずに書く**（古い版は必須。確認していない）。重複した行（`nokey` の `(1, 'x')` が 2 行）は、重複排除されずに両方残った。`Nullable` の列を `ORDER BY` に入れると `allow_nullable_key` が要る（エラー）。取り込み後の行の並びは保証しない。
    - **`UNIQUE` キー、外部キー**: ClickHouse に一意制約はない。`FOREIGN KEY` は構文エラー（`Expected one of: CHECK, ASSUME`）。**どちらも出さず、警告する**（「黙って落とさない」）。`CHECK` は書けて、違反はエラーになる（`CONSTRAINT c CHECK v > 0` に `-1` は `VIOLATED_CONSTRAINT`）が、MySQL の式の構文のままは通らないので、案では出さない。
    - **索引**: 二次索引は、`INDEX ix v TYPE minmax GRANULARITY 1`（スキップ索引）にできるが、MySQL の B-tree 索引と同じ働きではないので、案では出さず、警告する。
    - **生成列**: 本ツールは生成列を出さない（10.5 節）。ClickHouse には `MATERIALIZED`（保存。`SELECT *` に出ない。`INSERT` で値を指定するとエラー）と `ALIAS`（仮想）があるが、MySQL の式を ClickHouse の式に直せないので、**列ごと出さず、警告する**（PostgreSQL 向けと同じ）。
    - **`DEFAULT`**: `DEFAULT 1.50` は通り、既定値が使われた行も MySQL と一致した。`DEFAULT now64(3)` の `CREATE TABLE` も通った（既定値が使われた行は作っていないので、値は見ていない）。案は、式の既定値は直せる範囲（`CURRENT_TIMESTAMP` → `now64(n)`）だけ出し、あとは警告する（PostgreSQL 向けと同じ）。`AUTO_INCREMENT` は、本ツールがカウンタを復元しない（10.5 節）ので、列を整数にするだけ。
    - **ビュー**: `CREATE VIEW v AS SELECT id FROM child` は通り、`SELECT` の結果が一致した。MySQL の式を含むビューが通るかは見ていない。
  - **1 レコード 1 行の `INSERT` の取り込みの速さ（実測）**: 次の表 `big.orders`（`id BIGINT`、`customer_id INT`、`status ENUM`、`amount DECIMAL(12,2)`、`ratio DOUBLE`、`created DATETIME(3)`、`shipped DATE`、`name VARCHAR(100)`、`note TEXT`、`payload BLOB`。`NULL` を含む）の 10 万行を、MySQL 8.4 から `--target mysql` で出した（出力は 0.22 秒）。ClickHouse 用の書き換えは、先頭の `SET` と `USE` の 6 行を落とし、`0x...` を `unhex('...')` にするだけ（文字列の外だけを置き換える。Python で約 1 秒）。`clickhouse-client --multiquery --database big` に 1 ファイルを流した。
    - 既定（`--rows-per-insert 1000`。実際の文は 102 本。書き換え後 15.1 MB）: **7.3 秒**（ClickHouse の既定の `async_insert=1`）。`--async_insert=0` で **0.76 秒**。
    - `--rows-per-insert 1`（100000 本。書き換え後 17.9 MB）: `--async_insert=0` で **594 秒**（1 本あたり約 6 ミリ秒）。既定の `async_insert=1` では、**600 秒を超えても終わらなかった**ので止めた（結果は取っていない）。
    - 取り込んだ 10 万行（上の 594 秒の取り込みの後）は、MySQL と全列でバイト単位に一致した（`DECIMAL` は `3.70` と `3.7` の表示だけが違うので、100 倍した整数で比べた。`name` `note` `payload` は `HEX`、日時は文字列で比べた）。
    - 実行環境: Docker 29.8.2（OrbStack、Linux 7.2）、`linux/arm64`、ホストから `docker exec -i` で流した（起動だけで約 0.06 秒）。測ったのは 1 回ずつで、ばらつきは見ていない。
    - 読み取れること: 速さを決めるのは、1 つの `INSERT` に何行入れるか。**本ツールの既定（約 1000 行で 1 文）なら、10 万行は 1 秒未満（`async_insert=0`）から 7 秒（既定）で取り込める。1 文 1 行（`--rows-per-insert 1`）は約 10 分かかるので、ClickHouse 向けには案内しない。** 既定の `async_insert=1` は、文の数だけ遅くなる（上の 7.3 秒と 0.76 秒の差）。この版の既定は `async_insert=1`、`wait_for_async_insert=1`、`async_insert_busy_timeout_max_ms=200` で、文ごとにバッファの書き出しを待つためと考えられるが、確かめていない（1 文 1 行が遅い理由も調べていない）。これはサーバーの設定なので、ClickHouse 向けの案内を書くなら、復元の注意として書く。
  - 方針（案）: **専用の writer（`--target clickhouse`）を足せる。足す価値があるかは、使う人がいるかによる**。PostgreSQL 向けの writer を基にして、(a) 型を上の表にする（`TINYINT(1)` を `Bool` にせず、`UNSIGNED` を幅を上げずに `UInt` にし、`JSON` と `ENUM` と `CHAR` を `String`、`BIT` を整数にする）、(b) `CREATE TABLE` に `ENGINE = MergeTree ORDER BY ...` を付ける（主キー、またはなければ `tuple()`）、(c) リテラルを ClickHouse の書き方にする（バイナリは `unhex('..')`、`BIT` は整数、文字列は `\Z` を使わず `\x1A` か `char(26)`）、(d) ゼロ日付など入らない値はエラー、`FOREIGN KEY`・`UNIQUE`・二次索引・生成列は出さず警告する、の 4 点。ヘッダーは、`SET` を出さず、`USE` も出さない（`--database` で指定する前提にして、README に書く）。**ClickHouse は分析用で、MySQL の外部キーや一意性を持たないので、「MySQL の DB を丸ごと復元する」用途より、「分析用に取り込む」用途になる**。その用途なら、B-075（CSV / Parquet）の方が、取り込みも速く、型の問題も小さいと考えられるので、B-075 の結果を見てから、実装するかを決める。実装は別項目にする（B-156）。
  - 確認していないこと: ClickHouse 26.10 以外（LTS を含む）、`clickhouse-server` を `amd64` で動かしたとき、複数ノード・`Replicated*` のエンジン、`ENGINE` を `MergeTree` 以外にしたとき（`ReplacingMergeTree` など。重複排除の挙動）、HTTP インターフェース・ドライバ経由の取り込み（`clickhouse-client` だけ）、`--rows-per-file` で分けたファイル、複数の DB を持つ出力、`TIMESTAMP` の範囲の端（`2038-01-19` より後）、`DATETIME(6)` の `DateTime64(6)`、`SMALLINT` / `MEDIUMINT` を実際の表の列として（幅だけ確認）、`DEFAULT` の式と `ON UPDATE`、`FULLTEXT` / `SPATIAL` 索引、ビューの変換、`CHECK` 制約の式の変換、文字コードが `utf8mb4` 以外の列、`NUL` を含む `ENUM` / `SET`、並列の取り込み（複数ファイルを同時に流したときの速さ）、`clickhouse-client` を使わずに `INSERT` を流したときの速さ（HTTP の `async_insert`）。
- 【差異あり】StarRocks / Apache Doris と MySQL の差異（B-074。確認日: 2026-11-16。StarRocks は `starrocks/allin1-ubuntu:latest`（ダイジェスト `sha256:7f6041f6d537162a2627668565630e3204756f5e85b60944de3acc2d3abd96f8`。`VERSION()` は `8.0.33`、`@@version_comment` は `4.1.7-b81ff9c`）、Doris は `apache/doris:all-in-one-4.1.5`（`VERSION()` は `5.7.99`、`@@version_comment` は `doris version doris-4.1.5-release-917b20be838`）。どちらも FE と BE が 1 コンテナの単体構成で、既定の設定のまま。比較用は `mysql:8.4`（8.4.13）。3 つとも `linux/arm64`、Docker 29.8.2（OrbStack））。コードは変えていない。結論: **現在のバイナリは、どちらにもつないだだけで失敗する（`SET SESSION max_sort_length`）。MySQL 8.4 の出力は、どちらにも 1 つの表も復元できない（`ENGINE=InnoDB` と `DEFAULT CHARSET` が構文エラー）。読み出し元にするにも、どちらも `START TRANSACTION WITH CONSISTENT SNAPSHOT` を受け付けるのにスナップショットにならず（別の接続が足した行が見える）、`FLUSH TABLES WITH READ LOCK` も無いので、一貫性を保てない。Doris は、列の長さを超えた文字列を、エラーにせず切り詰める**。**判断（2026-12-06）: StarRocks と Doris には対応しない**。一貫したスナップショットが取れず（読み出し元にできない）、MySQL の出力も復元できない（復元先にできない）ので、実装の項目は積まない。README の Compatibility の表と対応外の一覧に書いた。
  - 方法: B-070 と同じ流れ。`mysql:8.4` に、生成列・`CHECK`・外部キー・降順と接頭辞のインデックス・`MyISAM`・`BIT` / `BLOB` / `JSON` / `ENUM` / `SET` / `YEAR` / `DATETIME(3)` / `DECIMAL(20,6)`・2 段のビューを持つ DB を作り（`probe`。3 表と 2 ビュー、5 行）、StarRocks と Doris には、同じ意味の DB を、それぞれの書き方で作った（`DUPLICATE KEY` と `UNIQUE KEY`、`DISTRIBUTED BY HASH(id) BUCKETS 1`、`replication_num = 1`。2 表と 2 ビュー、4 行）。`dialect` の全クエリは、`mysql` クライアントで同じ文を 3 つに流して比べた。3 つは同じ Docker のネットワークに置き、`mysql:8.4` のコンテナに `mysqldance` と `mysql` クライアントを入れて、そこからつないだ。`dialectFor` を変えた一時的なバイナリ（`go build -overlay`。リポジトリには入れていない）で、通らない文を 1 つずつ外して、次に何が失敗するかを確かめた。復元は、`mysql --force` で、ファイル名順に 1 ファイルずつ流した（`--force` なしでの挙動は確かめていない）。調べるためのスクリプトは、リポジトリに入れていない。
  - 現状の挙動（確認済み。`--ssl-mode disabled`）: 認証と接続は通る。StarRocks は主版 8 なので `mysql8`、Doris は `5.7.99` なので `mysql57` に振られ、どちらも拒否されない。そのあとのセッション設定の最初の `SET SESSION max_sort_length = 8388608` が、StarRocks は `Error 1193: Unknown system variable`、Doris は `Error 1105: ... Unknown system variable` で失敗して終わる。`sql_mode`、`sql_quote_show_create`、`time_zone`、`NAMES`、`TRANSACTION ISOLATION LEVEL REPEATABLE READ` は、どちらも通る（値が実際に効くかは見ていない）。StarRocks は `show_create_table_verbosity` も未知（`mysql8` の場合だけ使う）。
  - 失敗の連鎖（その文を外した一時的なバイナリで確認済み。どちらも `--no-lock` が必要）: (1) 表のエンジンが `StarRocks` / `Doris` で InnoDB ではないので、`--no-lock` なしでは `FLUSH TABLES WITH READ LOCK` の経路に入り、その前の `SET SESSION lock_wait_timeout` が未知の変数で失敗する。`--no-lock` では「its data is not covered by the consistent snapshot」の警告が表ごとに出る。(2) **StarRocks だけ**: `START TRANSACTION WITH CONSISTENT SNAPSHOT` のあとの最初の問い合わせが `Error 5305 (25P01): Explicit transaction only support begin/commit/rollback/insert/update/delete/set/select/show statements` で失敗する。`mysql` クライアントで、トランザクションの中の `EXECUTE`（プリペアドステートメント）が同じエラーになることを確かめた（`SELECT` / `SHOW` は通る）ので、本ツールの `?` つきの問い合わせ（Go のドライバがプリペアドステートメントで送る）が原因と考えられるが、ドライバの送信までは見ていない。(3) **StarRocks だけ**: トランザクションを張らない一時的なバイナリでは、`information_schema.VIEW_TABLE_USAGE` が無く（`Error 5502: Unknown table`）、`mysql8` の `viewDeps` が失敗する。`viewDefinitions` に替えると通る。(4) Doris は、`max_sort_length` を外し `--no-lock` を付ければ、そのまま最後まで通る（`mysql57` の `viewDefinitions` と `mysql57ColumnDefault` で）。StarRocks も、(2)(3) を外せば最後まで通った。
  - `dialect` のクエリの比較（確認済み。MySQL 8.4 は 3 表と 2 ビュー。StarRocks と Doris は 2 表と 2 ビュー）:
    - `TABLES`: 表の `ENGINE` は `StarRocks` / `Doris`、`TABLE_ROWS` は `0`（挿入した 2 行を反映していない）。ビューは、StarRocks は `ENGINE` が `NULL`、**Doris は `View`、`TABLE_ROWS` は `-1`**（MySQL は `NULL` と `NULL`）。
    - `COLUMNS`: `COLUMN_TYPE` が違う。StarRocks は `int(11)`、`decimal(20, 6)`（カンマのあとに空白）、`varchar(65533)`（`TEXT` の列）。Doris は `int(11)`、`decimalv3(20, 6)`、`string`（`TEXT` の列）。MySQL は `int`、`decimal(20,6)`、`text`。`EXTRA` は空。`COLUMN_DEFAULT` は、`probe` の列ではどれも `NULL`。別の表（`DEFAULT CURRENT_TIMESTAMP`、`AUTO_INCREMENT`）では、どちらも `CURRENT_TIMESTAMP`（文字列。MySQL 8.4 は式のとき `CURRENT_TIMESTAMP(6)` と `DEFAULT_GENERATED`）で、`AUTO_INCREMENT` の列の `EXTRA` は空（MySQL は `auto_increment`）。これらを `mysqldance` に読ませた結果は見ていない。
    - **`STATISTICS`、`KEY_COLUMN_USAGE` と `REFERENTIAL_CONSTRAINTS`、`TABLE_CONSTRAINTS` は、どちらも 0 行**（`uniqueKeys`、`defIndexes`、`defForeignKeys`、`defChecks` が空）。`UNIQUE KEY` / `PRIMARY KEY` / `DUPLICATE KEY` の表でも空。`SHOW KEYS FROM` と `SHOW INDEX FROM` も空。**キーの列は `SHOW CREATE TABLE` の `DUPLICATE KEY(...)` / `UNIQUE KEY(...)` にしか無い**。本ツールは、キーを見つけられない表を「キーなし」として扱い（外部ソート）、行の並びは内容で決まる。
    - `VIEW_TABLE_USAGE`: どちらも無い。`VIEWS.VIEW_DEFINITION`: StarRocks は書いたままの文（`SELECT id, name FROM p`）、**Doris はカタログ名つきに書き換える（`` `internal`.`probe`.`p` ``）**。MySQL は `` `probe`.`p` ``。Doris のビューを `viewDefinitions` が依存順に並べるかは、`v1` と `v2` の名前順と依存順が同じ表しか作っていないので、見分けられていない。
    - `SCHEMATA`: システムの DB は、StarRocks が `information_schema`、`_statistics_`、`sys`。Doris が `information_schema`、`mysql`、`__internal_schema`。本ツールの `systemSchemas`（`information_schema`、`mysql`、`performance_schema`、`sys`）に無い名前（`_statistics_`、`__internal_schema`）は、別の DB への参照として数えられる（影響は、ビューが読む DB の判定に限る。見ていない）。
  - `SHOW CREATE` の書式（`--target mysql` の出力。確認済み）: StarRocks は `` `id` int(11) NOT NULL COMMENT "" ``、`ENGINE=OLAP `（末尾に空白）、`DISTRIBUTED BY HASH(...) BUCKETS 1 `、`PROPERTIES (` に `"compression" = "LZ4"`、`"fast_schema_evolution"`、`"replicated_storage"`、`"replication_num"`。ビューは `` CREATE VIEW `v1` (`id`, `name`) SECURITY NONE AS SELECT id, name FROM p; ``。Doris は `` `id` int NOT NULL ``、`ENGINE=OLAP`、`PROPERTIES` に `"replication_allocation" = "tag.location.default: 1"`、`"storage_medium" = "hdd"`、`"light_schema_change"` など。ビューは `` CREATE VIEW `v1` ``、改行、`` (`id`,`name`) ``、改行、`` AS SELECT `internal`.`probe`.`p`.`id`, ... ``。**どちらも `SHOW CREATE TABLE` の結果が `;` で終わるので、出力のスキーマとビューのファイルに `;;` が出る**（`mysql` クライアントは通した。ほかのクライアントは見ていない）。データのファイルは、StarRocks と Doris で、同じデータなら**バイト単位で同じ**だった（`INSERT INTO ... VALUES (1,'one',1,'2026-01-02 03:04:05',12345678901234.123456,1.5,'line1 日本語 😀',NULL),` ...）。
  - **一貫性（確認済み。どちらも同じ）**: `START TRANSACTION WITH CONSISTENT SNAPSHOT` は通る（StarRocks は `{'label':'...', 'status':'PREPARE', 'txnId':'3'}` を返す。ロード用のトランザクションで、読み出しの一貫性とは別と考えられる）が、**スナップショットにならない**。トランザクションの中で `count(*)` が 2 のあと、別の接続が 1 行 `INSERT` すると、同じトランザクションの 6 秒後の `count(*)` が **3**（`ROLLBACK` のあとも 3）。`FLUSH TABLES WITH READ LOCK` は構文エラー（StarRocks は `Error 1064: Unexpected input 'FLUSH'`、Doris は `Error 1105: mismatched input 'FLUSH'`）。`UNLOCK TABLES` はエラーにならない。`--jobs 2`（Doris。`max_sort_length` を外した一時的なバイナリ）は、`SET SESSION lock_wait_timeout` が未知の変数で失敗した（StarRocks は実行していないが、`lock_wait_timeout` が未知なのは同じ）。`--target sqlite` と `--target postgres` は、現在のバイナリのままでは、どちらのサーバーでも `max_sort_length` で、writer を選ぶ前に失敗する（4 通りとも実行した）。**書き込みが止まっている前提でなければ、決定性が保てない**（本ツールは、止まっているかを確かめられない）。
  - **MySQL 8.4 の出力を復元する（確認済み。どちらも 1 つの表も作れない）**: `SET FOREIGN_KEY_CHECKS=0` と `SET UNIQUE_CHECKS=0`（全ファイルの 4・5 行目）が未知の変数でエラー。`SET NAMES`、`SET TIME_ZONE`、`SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO'`、`CREATE DATABASE ... /*!40100 ... */`（コメントなので無視される）、`DROP TABLE IF EXISTS`、`DROP VIEW IF EXISTS`、バッククォートで囲んだ識別子（`` ` `` の二重化を含む）、複数行の `INSERT` は通る。表の `CREATE TABLE` は、次のそれぞれが通らない（1 つずつ別の文で確認した）:

    | MySQL の書き方 | StarRocks | Doris |
    | --- | --- | --- |
    | `ENGINE=InnoDB` | `Unknown engine name: InnoDB` | `Do not support table with engine name = innodb` |
    | `DEFAULT CHARSET=utf8mb4`、`COLLATE=...`（表の後ろ） | 構文エラー（単独では `charset name utf8mb4 is not supported yet`） | 構文エラー |
    | 列の `CHARACTER SET ... COLLATE ...` | 構文エラー | 構文エラー |
    | `PRIMARY KEY (...)` を列の括弧の中に書く（`UNIQUE KEY` と `KEY` は、単独では試していない） | 構文エラー（`PRIMARY KEY(id)` を括弧の外に書き、`DISTRIBUTED BY` と並べれば通る） | 構文エラー（`PRIMARY KEY` の書き方自体が無い。`UNIQUE KEY(id)` を括弧の外に書けば通る） |
    | `FOREIGN KEY`、`CHECK`、`GENERATED ALWAYS AS` | 構文エラー | 構文エラー |
    | `AUTO_INCREMENT`、`DEFAULT '0'`、`DEFAULT CURRENT_TIMESTAMP`、`COMMENT` | 通る | 通る |
    | `ENGINE` も `DISTRIBUTED BY` も無い、キーも無い表 | 通る（既定の分散とキーのモデルは見ていない） | 通る（同上） |
    | ビューの `CREATE ALGORITHM=UNDEFINED SQL SECURITY DEFINER VIEW` | 構文エラー（`ALGORITHM` と `SQL SECURITY` を外した `CREATE VIEW v AS select ... AS ...` は通る） | 同じ |

    型は、1 つずつ列にして `CREATE TABLE` を試した（`DUPLICATE KEY(id) DISTRIBUTED BY HASH(id) BUCKETS 1`）:

    | MySQL の型 | StarRocks | Doris |
    | --- | --- | --- |
    | `TINYINT` / `SMALLINT` / `INT` / `BIGINT`、`FLOAT` / `DOUBLE`、`DECIMAL(20,6)` / `DECIMAL(38,10)`、`CHAR` / `VARCHAR`、`TEXT`、`DATE`、`DATETIME`、`BOOLEAN`、`JSON` | 通る | 通る |
    | `DECIMAL(65,30)` | 通る | `Column of type Decimal256 with precision 65 in not supported` |
    | `DATETIME(3)` / `DATETIME(6)` | 構文エラー | 通る（`DATETIME(6)` に `'2026-11-16 09:52:56.432632'` を入れて、そのまま戻った） |
    | `BINARY(n)` / `VARBINARY(n)` | 通る（値は見ていない） | `doris do not support varbinary create table`（`BINARY` は構文エラー） |
    | `UNSIGNED` の整数、`TINYTEXT` / `MEDIUMTEXT` / `LONGTEXT`、`TINYBLOB` / `BLOB` / `LONGBLOB`、`TIMESTAMP`、`TIME`、`YEAR`、`BIT(n)`、`ENUM`、`SET`、`GEOMETRY` | 通らない | 通らない |

    値の書き方: `b'1010101010'`（`BIT`）は、StarRocks が構文エラー、Doris が `Unknown column 'b'`。`0x00FF10`（本ツールがバイナリ列に出す形）は、StarRocks が `Column '0x00FF10' cannot be resolved`（Doris は、バイナリの型が作れないので見ていない）。エスケープは、Doris で `'line1\nline2'` の `\n` が改行（`0A`）になった。StarRocks は、同じ文が `Insert has filtered data` で失敗した（`varchar(10)` に入れた文字列が長かったためと考えられる）ので、エスケープは見ていない。
  - **黙って値が変わる・変わりうるもの（確認済み）**: (1) **Doris は、`varchar(5)` に `'abcdefghij'` を入れると `abcde` になり、エラーも警告も出ない**（`enable_insert_strict` は既定の `true` のまま。`NOT NULL` の列への `NULL` は、同じ設定でエラーになった）。StarRocks は `Insert has filtered data` でエラー（理由の詳細は読んでいない）。MySQL の出力から復元するなら、列の長さは元と同じなので起きないが、StarRocks / Doris 向けの writer が `TEXT` や `JSON` を長さのある型に直すなら、長さを必ず足りるようにする必要がある。(2) `UNIQUE KEY` の表（StarRocks と Doris の両方）は、**同じキーを 2 回入れると、後の行だけが残る**（`(1,'a'),(1,'b')` が `(1,'b')` の 1 行。StarRocks の `PRIMARY KEY` の表は、入れていないので見ていない）。`DUPLICATE KEY` の表は、同じ行が 2 行とも残った。MySQL の主キーのある表からなら、キーが重複しないので起きない。なお `TABLE_ROWS` は、挿入直後も `0`（上）で、行数の見積もりには使えない。
  - 往復（確認済み。`--force`）: (1) StarRocks の出力（`--no-lock` と、`mysql8` の一時的な変更を入れたバイナリ）を、`DROP DATABASE IF EXISTS probe` で消した同じ StarRocks に流して、`SET FOREIGN_KEY_CHECKS` と `SET UNIQUE_CHECKS` のエラー（各ファイルに 2 つ）以外はエラーなく復元でき、取り直した出力が、**スキーマ・データ・ビューとも元とバイト単位で一致した**。(2) Doris の出力を、同じように `probe` を消した同じ Doris に流して、同じ 2 つのエラーだけで復元でき、スキーマとデータは**一致した**が、**ビューのファイルは一致しなかった**（Doris が `CREATE VIEW` の本文を `` `internal`.`probe`.`p`.`id` AS `id` `` と、列の別名を足して書き直すため。もう 1 回往復して固定点になるかは見ていない）。
  - 確認していないこと: StarRocks 4.1.7 と Doris 4.1.5 以外の版（StarRocks 3.x、Doris 2.x / 3.x）、`amd64`、複数の FE・BE の構成（`replication_num` が 1 より大きいときの復元、`BUCKETS` の数による挙動）、TLS と `mysql_native_password` 以外の認証、権限、`UNIQUE KEY` / `PRIMARY KEY` のモデルの表の読み出し（`mysqldance` で実際に出して比べていない）、`MAP` / `ARRAY` / `STRUCT` / `BITMAP` / `HLL` などの型を持つ表の読み出し、マテリアライズドビューと、ビューの `COMMENT` やセキュリティの指定、外部カタログ（Doris の `internal` 以外）、`--rows-per-file` で分けたファイル、10 万行以上の取り込みの速さ（OLAP は 1 レコード 1 行の `INSERT` が遅いと考えられるが測っていない）、Stream Load などの専用の取り込み、`--jobs` 2 以上、`STATISTICS` が空のときの外部ソートの実測（出力の並びは 2 行でしか見ていない）、StarRocks のエスケープ（`\n` など）。
  - 方針（案）: **読み出し元としては対応しない**（README の表に `Fails` と書く）。**復元先としては、専用の writer（`--target starrocks` / `--target doris`）が要る。`--target mysql` の流用はできない**。読み出し元に対応しない理由は、(a) どちらも読み出しの一貫性を保証できず（上の「一貫性」）、本ツールの「同じデータなら全ファイルがバイト単位で一致する」を、書き込みが止まっているという利用者の約束にしか頼れなくなる、(b) キーの列が `information_schema` に出ないので（`STATISTICS` が空）、`SHOW CREATE TABLE` の解析が要る、(c) 出力が `ENGINE=OLAP` と `DISTRIBUTED BY` つきの StarRocks / Doris 専用の形になり、MySQL へ戻せず、同じ種類のサーバーにしか戻せない（往復はできる）、の 3 点。それでも対応する場合は、`dialect` に `starrocks` と `doris` を足す: (1) `dialectFor` は `VERSION()` だけを見るが、`8.0.33`（StarRocks）と `5.7.99`（Doris）は本物の MySQL の版に見えて見分けられないので、`@@version_comment`（`4.1.7-b81ff9c`、`doris version ...`）も見る（B-070 の TiDB は `VERSION()` に名前が出るので、これは新しい要件）、(2) セッション設定から `max_sort_length` を外す（StarRocks は `show_create_table_verbosity` も）、(3) `START TRANSACTION` を張らず、`--no-lock` を既定にして、書き込みが止まっている前提を警告に出す（黙って落とさない）。復元先の writer を作るなら、DuckDB・ClickHouse と同じく PostgreSQL 向けを基にして、(a) 先頭は `SET NAMES`、`SET TIME_ZONE` だけにする（`FOREIGN_KEY_CHECKS` と `UNIQUE_CHECKS` を出さない）、(b) 型を、作れる型に直す（`UNSIGNED` は 1 段広い符号つき（`BIGINT UNSIGNED` は `LARGEINT`。両方で `LARGEINT` の列に `18446744073709551615` を入れて、そのまま戻った。`UNSIGNED` の他の幅は見ていない）、`BLOB` 系・`TINYTEXT` 系・`ENUM`・`SET` は文字列、`BIT`・`YEAR` は整数、`TIME` は文字列。変換は、行の値も合わせる必要がある）、(c) `ENGINE=OLAP`、キーのモデル（MySQL の主キーがあれば StarRocks は `PRIMARY KEY`、Doris は `UNIQUE KEY`、なければ `DUPLICATE KEY`）、`DISTRIBUTED BY HASH(キー) BUCKETS n`（`n` は固定値にする。決定性のため）、`PROPERTIES ("replication_num" = ...)` を付ける、(d) `FOREIGN KEY`・`CHECK`・生成列・二次索引は出さず警告する（「黙って落とさない」）、(e) ビューは `ALGORITHM` と `SQL SECURITY` を外す、(f) バイナリのリテラルを、通る書き方にする（StarRocks は `0x...` が通らない）の 6 点が要る。**ただし、OLAP の DBMS は、1 レコード 1 行の `INSERT` より、CSV や Parquet の取り込みのほうが自然なことがあるので、B-075 の結果を見てから、実装するかを決める**。実装は、必要になったら別項目にする（DuckDB の B-155、ClickHouse の B-156 と同じ並び）。
- **トリガー・ルーチン・イベントのファイルの先頭に `/*!999999\- enable the sandbox mode */` を足せるか（B-086。確認済み。足さない）**: これらのファイルは本体を生で書く（`writeDelimited`）ので、`mysql` クライアントのコマンド（`\!` はシェル実行）が本体に混ざると、復元時に動く恐れがあった。Docker の `mysql:8.0`（サーバー 8.0.46）、`mysql:8.4`（8.4.13）、`mysql:5.7.44` の中の `mysql` クライアントに、本体だけが違うトリガーのファイル（`USE d; DELIMITER $$ DROP TRIGGER IF EXISTS t1$$ CREATE TRIGGER ... $$ DELIMITER ;`。`--force` つき）を標準入力から流し、`\! touch /tmp/m_...` が作るファイルの有無で、シェルが動いたかを見た。
  - **`\!` は、実際に動く（3 つの版で同じ）**: (1) 本体の**行の途中**（`SET NEW.a = 1; \! touch ...`）と、(2) 文の**継続行の行頭**（`SET NEW.a =` の次の行が `\! touch ...`）は、シェルが動いた。(3) `/* ... */` の**コメントの中**の `\!` と、(4) `'...'` の**文字列の中**（改行をまたぐもの）の `\!` は、動かなかった（クライアントはコメントと引用符の中を読み飛ばす）。`DELIMITER` で始まる行だけをエラーにする今の検査（B-046）では、(1) と (2) を防げない。コメントの中・文字列の中で動くという B-046 の心配は、外れた。
  - **先頭行は効かず、復元を壊す**: 先頭に `/*!999999\- enable the sandbox mode */` を足しても、**3 つの版とも**、(1) と (2) のシェルは動いた（サンドボックスにならない）うえに、クライアントが `ERROR at line 1: Unknown command '\-'.` を出した（`/*!999999 ... */` は、サーバー側のバージョンコメントなので、クライアントは先頭の `\-` をコマンドとして読む）。`--force` なしの挙動（`docker-entrypoint-initdb.d` は付けない）は、実行していない。先頭行は、サンドボックスの機能を持つ新しいクライアント（最近の `mysqldump` の出力を流す相手）向けで、この 3 つの版のクライアントには効かない。**先頭行は足さない。出力は変えない**。5.7 と MariaDB の復元の確認は、出力を変えないので不要にした（`mariadb:11.4` のイメージは `mysql` の名前のクライアントを持たないので、MariaDB のクライアント（`/*M!999999\- ... */` の形）は流していない）。
  - **別の方法（未実施）**: `mysql --system-command=OFF`（復元側の設定。本ツールは指定できない）、本体の `\` の検査（`NO_BACKSLASH_ESCAPES` かどうかに関わらず、行頭や `;` の後ろの `\!` を拒否する）、`PREPARE` + 16 進リテラルは、いずれも実装も実機確認もしていない。拒否するなら、クライアントが「引用符とコメントの外」で `\` から始まるコマンドを読むので、本体を字句解析する必要があり、誤検出（文字列の中の `\\`）と見逃しを両方確かめる必要がある。別項目にする。
  - **B-162 で、本体の `\` の検査を実装した**（次の項目）。`--system-command=OFF` の案内と `PREPARE` は、取らなかった。
- **クライアントは本体をどう読むか。`\` の検査はどう読めばよいか（B-162。確認済み。実装した）**: 区切りを `//` にして、`SET SQL_MODE` の後ろに本体を 1 つ置いたファイルを、`--force` つきで同じイメージの中のクライアントに流し、`\! touch` のファイルの有無とエラーを見た。版は、`mysql` の 5.7.44、8.0、8.4、9 と、`mariadb` の 10.11、11.4。9 のクライアントはシェルを実行せず `Unknown command '\!'` を出すが、コマンドとして読むことは同じ。使い捨てのスクリプトはリポジトリに入れていない。
  - **全部の版で同じ**: `NO_BACKSLASH_ESCAPES` を `SET SQL_MODE` した後は、`'...'` と `"..."` の `\` をエスケープと読まない（`'\' \! x` が動く）。`` `...` `` の中の `\` はエスケープでない。`/*! ... */`（版の番号つきも）の中はコードとして読む。`--` は、後ろが空白、タブ、改行、`\v`、`\f`、`\r` のときだけコメント（`\x01`、`\x1f`、`\x7f` は違う）。`#` は `\n` まで（`\r` では終わらない）。
  - **版で違う**: `/*+ ... */` は、MySQL のクライアントでは中の引用符を読まないが `\` コマンドは実行し、MariaDB ではただのコメント。`/*M! ... */` は MariaDB ではコード、MySQL ではコメント。`ANSI_QUOTES` のとき、MariaDB は `"..."` の `\` をエスケープと読まず、MySQL は読む。8.4 と 9 は `$tag$ ... $tag$`（タグは ASCII の英数字と `_`。直前が ASCII の英数字、`_`、`$` なら始まらない）を引用として読み、5.7、8.0、MariaDB は読まない。
  - **サーバー（8.4）が保管する形**: `SHOW CREATE PROCEDURE` は、`/*+ \! x */`、`/*M! \! x */`、`/* \! x */` をそのまま返し、自分の版より新しい `/*!999999 ... */` は取り除いた。ヒントの形は、実在する本体で、MySQL のクライアントがシェルを実行する。
  - **クライアントのソース**（`client/mysql.cc` の `add_line`。MySQL 5.6、5.7.44、8.4.6、MariaDB 11.4.5）で分かった読み。上の黒箱の確認では出なかった。(1) `/*!` と `/*+` の中にいるという状態は、**行ごとに初期化される**（引用と `/* */` は次の行に続く）。複数行のヒントは、2 行目から引用符を読む。(2) `/* ... */` の中に `/*!` や `/*+` があると、次の `*/` ではコメントが閉じない。(3) ヒントの中では、区切りと行コメントを読まない。(4) 5.6 は `/*+` をただのコメントと読む。(5) `ANSI_QUOTES` を MariaDB のクライアントが知るのは、サーバーがその状態を返すときだけと考え、MariaDB の読みは有りと無しの両方を試す（MySQL に MariaDB のクライアントで復元する組み合わせは、実機で確かめていない）。
  - 【判断】検査（`internal/schemafile/clientcommand.go` の `hasClientCommand`）は、近似の字句解析ではなく、`add_line` の状態機械を写す。MySQL（5.6 以前、5.7 と 8.0、dollar quote のある版）と MariaDB の読みを全部試し、どれか 1 つで引用符とコメントの外に `\` があるか、引用、`/* */`、ヒントが閉じないまま本体が終われば、エラーにする。`\` のエスケープありの読みは、`sql_mode` に関わらず必ず試す（`NO_BACKSLASH_ESCAPES` で末尾が `\` の文字列は、拒否することがある）。非 ASCII のバイトが名前の一部かはクライアントの文字集合でバイトごとに違うので、引用符とコメントの外の `$` が非 ASCII の隣にあれば拒否する。条件と偽陽性は `README.md` の「Client commands in bodies」。
  - **差分ファジング**: 引用符、コメントの記号、`\`、改行、`$$` などの断片をランダムに並べた本体を作り、実クライアント（`--force`、区切り `~~~`、`--default-character-set` は utf8mb4 と latin1）が `\! touch` を実行した本体を、検査がすべて拒否することを確かめた。最後の実装で、`mysql` の 8.4（8,000 件）、8.0（4,000 件）、5.7.44（4,000 件）、5.6.51（5,000 件）、5.5（4,000 件）、`mariadb` の 11.4（6,000 件）、10.11（4,000 件）で、見逃しは 0。サーバーが受け付ける本体かは問わない。使い捨てのスクリプトはリポジトリに入れていない。
  - **ほかに分かったこと**: 本体の文字列に NUL バイトがあると、8.4 の `SHOW CREATE PROCEDURE` はそこで切れた文を返した（B-264）。引用の中で切れるので、今回の検査でエラーになる。行コメントで終わる本体は、`writeDelimited` が区切りを同じ行に書くので復元できない（レビューで 8.4 を確認。B-265）。
  - **NUL バイトの書き換え（B-264。確認済み。実装した）**: 2026-12-20 に、Go のドライバで作り直して確かめた（`mysql` 8.4 / 5.7.44、`mariadb` 10.11 / 11.4）。黙って短い本体を出力する経路は見つからなかった。8.4 のプロシージャは NUL の位置で切れ、引用か `/* */` の中なので B-162 の検査がエラーにする。5.7 のプロシージャは `SHOW CREATE` が error 1457 で失敗する。`#` コメントや識別子の中の NUL は、`CREATE` が error 1064 で失敗する。別の不具合として、`SHOW CREATE` が生の NUL を返すオブジェクト（全サーバーのトリガー、MariaDB のプロシージャ）は、ダンプが成功し、復元が `ASCII '\0' appeared in the statement` で失敗した（8.4 と 11.4）。そこで `escapeNULByte`（`internal/schemafile/nulbyte.go`）が、文字列リテラルの中の生の NUL を `\0` の 2 文字に書き換える（`dropSetCreate` が `checkBody` の前に呼ぶ）。NUL の直前に、エスケープする側の `\` があるときは 2 バイトをまとめて `\0` にする（`\\` + NUL は `\\\0`）。文字列は `sql_mode`（`NO_BACKSLASH_ESCAPES`、`ANSI_QUOTES`）で読む。エラーにするもの: `NO_BACKSLASH_ESCAPES` の本体の NUL、コメント・引用符つきの名前・文字列の外の NUL、閉じない文字列、サーバーによって実行かコメントかが分かれる `/*M! */` と版つきの `/*!NNNNN */` の中の NUL。エラーはオブジェクト名だけを示し、本体は含めない。そのオブジェクトの出力だけ `SHOW CREATE` と一致しなくなるが、復元先を再びダンプすると同じ出力になる。順序は、NUL の書き換え、`checkBody`、区切りの前の改行（B-265）、`chooseDelimiter`。統合テストは `TestTriggerWithNULByteRestores`（`task test:integration` の 8.0 / 8.4 で確認）と `TestProcedureWithNULByteRestoresOnMariaDB`（`task test:integration:mariadb` の 10.11 / 11.4 で確認）。`-- ` コメントの中の NUL は実機では試しておらず、コメントとして扱ってエラーにする。
  - **行コメントで終わる本体（B-265。実装した）**: `dropSetCreate` が、本体が行コメント（`#`、`-- `）で終わるときだけ、本体の後ろに `\n` を足す。`writeDelimited` はそれに区切りを続けるので、区切りは次の行に書かれ、`chooseDelimiter` は改行つきの文面を見る。行コメントで終わるかは、B-162 の `findsCommand` と同じ字句解析（`clientReading.scan` の 2 つ目の戻り値）を全ての読み方で試し、どれか 1 つが最後の行をコメントで終えれば改行する。文字列・`/* */`・ヒントの中の `--` / `#` では改行しない。ほかの本体の出力は 1 バイトも変わらない（固定の期待値の単体テスト）。常に改行する案は、全ファイルに差分が出るので、ダンプをエラーにする案は、元の DB の定義を直すまでダンプできないので取らなかった。統合テストは `TestLineCommentEndRestores`（ドライバでトリガー・プロシージャ・イベントを作り、ダンプ、復元、再ダンプを比べる）。
  - **対象外（確認した問題。B-266）**: クライアントの文字集合が `cp932`、`sjis`、`gbk` だと、非 ASCII の文字の直後の `\` が文字の 2 バイト目になり、文字列の中の `\!` が実行された（8.4 のクライアント）。**データのファイルの値でも同じ**で、B-162 より前からの問題。`big5` では、試した 1 文字では動かなかった。
  - **B-266 の実装（案 A。確認済み）**: 全ファイルのヘッダー（`datafile.HeaderSettings`）の先頭に `\C utf8mb4` の行を足した。末尾の `;` は付けない（付けると文字集合の名前の一部になり、`Character set 'utf8mb4;' is not a compiled character set` になる）。`charset utf8mb4` でも効くが、名前つきコマンドは `--skip-named-commands` で切れるので、`\C` にした。値から作った実際の出力（`あ'あ\! touch <marker> #` を値と、トリガーの本体に持つ）を、`--default-character-set` が `cp932`、`sjis`、`gbk`、`gb18030`、`big5`、`utf8mb4`、`latin1` のクライアントで復元し（8.0、8.4）、どれも実行されず、値は元のままだった。先頭の行を外すと、`cp932`、`sjis`、`gbk`、`gb18030` は実行された（`big5` はこの値では実行されない）。手書きの出力を同じ形で、`mysql` の 5.5.62、5.6.51、5.7.44、9 と `mariadb` の 10.11、11.4 のクライアントに流し、エラーなしで、どれも実行されず、行が入った（`gb18030` は 5.5、5.6 と `mariadb` のクライアントが知らない文字集合）。**守れない読み手**: `\C` を読まない、`mysql` / `mariadb` 以外のもの（ファイルをそのままサーバーへ送る経路は構文エラーになる）。テストの復元の補助（`clientStatements`）は、DELIMITER と同じく `\C` の行を読み飛ばす。`--target sqlite` / `postgres` の出力は変えていない。
  - **B-266 の判断**: `gb18030` は `cp932`、`sjis`、`gbk` と同じ扱い（行がないと実行され、あると実行されない）。`big5` は行がなくても実行されなかったので、行が効くことを `big5` では示せない。「安全」とも「危険」とも言わず、行は `big5` にも付く（害はない）。**既存の出力への影響**: 全ファイルの 1 行目が変わるので、git で管理している出力は、更新後の最初のダンプで全ファイルに 1 行の差分が出る（1 回だけ）。
  - **確認していないこと**: `--named-commands`、`--binary-mode`、utf8mb4 と latin1 以外の接続のほかの形。
- **同じ形を `mysqldump` / `mariadb-dump` はどう扱うか。復元の文字集合は何で決まるか（B-162 の後の確認。B-207、B-264、B-265、B-266 の実装で参照する）**: Docker の `mysql:8.4`（`mysqldump` 8.4.13）と `mariadb:11.4`（`mariadb-dump` 11.4.13）で出力し、同じイメージのクライアントで復元した。使い捨てのスクリプトはリポジトリに入れていない。
  - **本体の `\!`**: `mysqldump` はそのまま出力し、ヒントの形は 8.4 のクライアントで終了コード 0 のまま実行された。`mariadb-dump` は先頭に sandbox の行（`/*M!999999\- enable the sandbox mode */`）を書く。
  - **本体の NUL バイト**: どちらも途中で切れた本体を出力し、復元は構文エラー。
  - **行コメントで終わる本体**: `mysqldump` は区切りを同じ行に書き、復元に失敗した。`mariadb-dump` は区切りを次の行に書き、復元できた。
  - **復元側の守り（`\!` 単体で確認）**: 8.4 のクライアントは指定なしでは実行し、`--system-command=OFF` で止まる。9 のクライアントは指定なしで止まる。MariaDB 11.4 は sandbox の行か `--sandbox` で止まる。シェルを止めるだけで、引用のずれは防がない。
  - **復元の文字集合**: 効くのはファイルを読むクライアントの指定だけ。`cp932` で起動したサーバーの `cp932` の列からのダンプも、`mysqldance` と `mysqldump` の両方で UTF-8（`SET NAMES utf8mb4`）になり、同じサーバーへ `utf8mb4` か指定なし（このコンテナでは `latin1`）で復元すると実行されず、`--default-character-set=cp932` で実行された。`SET NAMES` はクライアントの行の読み方を変えない。
  - **`cp932` で実行される条件**: 実際の出力は値の `\` を二重にするので、非 ASCII の直後の `\` が 1 つ食われるだけでは足りない（`Unknown command` で止まる）。引用が閉じた後ろで、もう一度食われて `\` が 1 つになる値だと実行される。**確かめるときは、手書きの SQL でなく、値から実際の出力を作る**。`sjis` と `gbk` は手書きの SQL でだけ確かめた。`big5` は 1 文字だけ試して動かず、`gb18030` は試していない。
  - **シェルでなく SQL を混ぜる形**: 単純な値 1 つは、サーバーが `utf8mb4` で読んで構文エラーになり、実行されなかった。できないという確認ではない（`--force` の復元は未確認）。
  - **関連する公開情報**: 多バイト文字で `\` が食われる問題は CVE-2006-2753（クライアント側のエスケープ）、ダンプの復元でクライアントのコマンドが動く問題は PostgreSQL の CVE-2025-8714 などがある。値と復元時の文字集合の組み合わせを扱う勧告は、数回の検索では見つからなかった。
  - **確認していないこと**: 日本語の Windows などで、指定なしや `auto` のクライアントがどの文字集合を選ぶか。`cp932` で書かれたダンプ（`mysqldump --default-character-set=cp932`）の復元。
- **トリガーの本体に `DELIMITER` で始まる行があるとき、クライアントは何をするか。変えずに出力できるか（B-103。確認済み）**: トリガー・ルーチン・イベントのファイル（`writeDelimited`）は、本体に `DELIMITER` で始まる行があるとエラーにしている（B-046。`hasDelimiterLine`）。理由は「クライアントがコマンドとして実行する」だったので、実機で確かめた。コードは変えていない。
  - **方法**: Docker の `mysql:8.0`（サーバーとクライアントが 8.0.46）、`mysql:8.4`（8.4.13）、`mariadb:11.4`（11.4.13。クライアントは `mariadb` 15.2）。いずれも aarch64。`writeDelimited` と同じ形のファイル（ヘッダー、`DELIMITER //`、`CREATE TRIGGER ... //`、`DELIMITER ;`）を、同じイメージの中のクライアントに標準入力から流した（`--force` なし）。`mysql` コマンドの引数は `-uroot -h127.0.0.1` だけ。結果は、(1) 終了コードとエラー、(2) 復元後に 1 行入れて、トリガーが `NEW.a` と `NEW.b` に入れた値（`b` は 16 進で比べた）、(3) `information_schema.TRIGGERS.ACTION_STATEMENT` を元の本体と 1 バイトずつ比べた、の 3 つで見た。`SHOW CREATE TRIGGER` の出力は見ていない。`/docker-entrypoint-initdb.d` は、`docker create` したコンテナに `docker cp` でファイルを置いてから起動し、標準入力で復元できたケースを 1 ファイルにまとめて流して、本体が標準入力の結果と同じに保管されることを確かめた（3 つのイメージとも同じ）。使い捨てのスクリプトはリポジトリに入れていない。
  - **結果（クライアントは既定の設定。3 つの版で同じ。違いは欄に書いた）**:

    | 本体の中の位置 | 8.0.46 | 8.4.13 | MariaDB 11.4.13 |
    | --- | --- | --- | --- |
    | `'...'` の**文字列の中**の行頭 `DELIMITER ;`（`delimiter ;`、空白やタブで字下げしたもの、`DELIMITER $$` も同じ） | 復元でき、値も本体も元のまま | 同左 | 復元でき、値は元のまま。本体は、サーバーが文字列の改行を `\n` に書き直して保管する（クライアントのせいではない） |
    | `/* ... */` の**コメントの中**の行頭 `DELIMITER ;` | 復元できる。コメントは本体から消える | 復元できる。コメントは本体に残る | 復元できる。コメントは本体から消える |
    | **文の途中の行頭** `DELIMITER ;`（SQL としては不正な行） | クライアントは**実行しない**。行はそのままサーバーに渡り、構文エラー（1064）。行の改行は落ちる | 同左 | 同左 |
    | 引用符とコメントの外の、**行頭（桁 0）が `delimiter` で始まる行**（識別子 `delimiter_n + 1;`、`DELIMITER_n`、`delimiter + 1;`） | 復元できるが、**その行の末尾の改行が落ちる**（`...delimiter_n + 1;  SET NEW.b` のように次の行につながる）。値は正しい | 同左 | 同左 |
    | 上の次の行が、字句としてつながると意味が変わるもの（`delimiter_n` の次の行が `DIV 2;`） | `delimiter_nDIV 2` になり、構文エラー | 同左 | 同左 |
    | 上の行を、空白 1 つ・2 つ・タブで字下げしたもの。`delim`（`delimiter` より短い）。行の途中・行末の `delimiter`（`DECLARE delimiter INT`、`delimiter` の直後で改行）。`` `delimiter` ``。 | 改行は落ちない。復元できる | 同左 | 同左 |
    | 行頭の `delimiter` の行に `-- ...` や `# ...` の行コメントが付いたもの | 改行は落ちない（コメントはクライアントが消す）。復元できる | 同左 | 同左 |

    `--named-commands`（`-G`。`docker-entrypoint-initdb.d` は付けない）をつけたクライアントでは、文字列・コメントの中の行は上と同じで、復元できる。**文の途中の行頭 `DELIMITER ;` と、行頭の `delimiter + 1;`（語そのものと、その後ろの空白）は、クライアントがコマンドとして実行した**（`DELIMITER` の後ろの引数が区切りになり、文が途中で切れて構文エラー）。`delimiter_n` のように語がつながっているものは、コマンドにならない。
  - **本体の行頭をずらす方法は、値を変えるか、本体を変える**: (1) 行頭に空白を 1 つ足す（`'x\n DELIMITER ;\ny'`）と、**文字列の値が変わる**（3 つとも。入れた行の `b` が `x\n DELIMITER ;\ny` になった）。文字列の中は、ずらさずにそのまま出すしかない。(2) 文字列の改行を `\n` のエスケープに書き直すと、値は同じ（`sql_mode` が空のとき。`NO_BACKSLASH_ESCAPES` のときは変わるはずだが見ていない）。ただし MySQL 8.0 / 8.4 は、エスケープを実際の改行に直して保管した（`ACTION_STATEMENT` が元の本体と違う。次に取り直したダンプでは、行頭の `DELIMITER` の行が戻る）。MariaDB はエスケープのまま保管した。(3) `CONCAT('x', CHAR(10), 'DELIMITER ;', ...)` に書き直すと、値は同じで、どれもそのまま保管された。ただし、本体の書き方を変える。(2) と (3) は、本体を字句解析して文字列の位置を知らないとできない。
  - **結論**:
    1. **既定のクライアントは、本体の中の `DELIMITER` の行をコマンドとして実行しない**（`docker-entrypoint-initdb.d` も同じ）。B-046 の「クライアントが実行するため」は、`--named-commands` のときだけ当たる。
    2. **今の検査は広すぎる**。字下げを除いて `DELIMITER` で始まる行を全部拒否するので、(a) 文字列・コメントの中の行（実機で、値も本体も変わらず復元できる）と、(b) 字下げした行（クライアントは何もしない）も拒否している。
    3. **本当に危ないのは、引用符とコメントの外の、桁 0 の `delimiter` で始まる行だけ**。クライアントがその行の改行を落とし、復元した本体が元と変わる（実機では、つながり方によって構文エラーになった。黙って別の意味になる例は、試した範囲では出なかったが、ないとは言えない）。`--named-commands` の復元先では、語そのもの（`delimiter` と空白）がコマンドとして動く。なお `delimiter_n` のような変数の名前でも、行頭に書くと改行が落ちる。
    4. **本体を変えずに出力できるのは、文字列・コメントの中の行**。引用符とコメントの外の、桁 0 の行は、本体を変えない出力の方法がない（クライアントが改行を落とす）。空白を 1 つ足せば、引用符とコメントの外なら値は変わらないが、本体の文字が元と違ってしまう。
    5. 【判断（案）】検査を、**引用符とコメントの外の、桁 0 の `delimiter`（大文字小文字を区別しない）で始まる行**だけをエラーにする形に狭める。本体は変えない（`SHOW CREATE` と一致する出力を保つ）。空白を足す案は、出力が元と違うので取らない。文字列とコメントの位置を知るための字句解析が要るので、B-162（`\` コマンドの検査）と共有する。実装は別項目にした（B-207）。ルーチンとイベントは同じ経路（`writeDelimited`）だが、今回は**トリガーでしか確かめていない**。
  - **B-207 の実装（確認済み）**: `hasDelimiterLine`（`internal/schemafile/clientcommand.go`）を、B-162 の `findsCommand`（`add_line` の状態機械）に「行頭（桁 0）が `delimiter`（大文字小文字を区別しない）で始まる行が、引用符・`/* */` コメント・ヒントの外にある」の検出を足したものに置き換えた。`hasClientCommand` と同じ全ての読み方（`clientReading`。`NO_BACKSLASH_ESCAPES` の読みも）を試し、どれかが見つければ拒否する。引用符やコメントが閉じないまま終わる本体は、`hasClientCommand` が拒否するので、ここでは見ない。エラー文は変えていない。字下げした行と、文字列・コメント・行コメントの中の行は通る。実機の突き合わせ: Docker の `mysql:8.4` と `mariadb:11.4`（クライアントは `mysql` と `mariadb`。`-N -B`、`--force` なし）に、`DELIMITER //` で区切った 1 つの文を流した。本体は `SELECT 4 AS delimiter_x ORDER BY` の次の行に `delimiter_x`、その次の行に `ASC` を置いた形で、改行が落ちると `delimiter_xASC` になって構文または列のエラーになり、落ちなければ `4` が出る。12 の本体（桁 0 の小文字・大文字、空白とタブの字下げ、文字列の中、`/* */` の中、行コメントの中の引用符の後、閉じた文字列・閉じたバージョンコメント・閉じた `/* */`・ヒント・`''` の後、の行頭）で、クライアントが壊れる本体と検査が拒否する本体は 2 つのクライアントとも一致した。使い捨てのスクリプトはリポジトリに入れていない。確認していない版・組み合わせは下の「確認していないこと」のまま（5.7 / 5.6 / 5.5 / MariaDB 10.11 のクライアント、ルーチンとイベントの本体など）。
  - **確認していないこと**: MySQL 5.7 / 5.6 と MariaDB 10.x のクライアント、x86-64、`mysql` の `source` コマンドで読ませる場合、`--binary-mode`、`NO_BACKSLASH_ESCAPES` のサーバー、`/*! ... */`（バージョンコメント）や `/*+ ... */`（ヒント）の中の行頭、`SHOW CREATE TRIGGER` の出力との比較、ルーチンとイベントの本体、改行が CRLF の本体、行頭の `delimiter` に続く文字が空白以外（`delimiter_n` のほか `delimiter(` など）のときの全ての組み合わせ。
- 【確認済み】権限がなくてサーバーが列挙しないトリガー・ルーチン・イベントを黙って落とさない（B-110）。
  - 確認したバージョン: MySQL 8.0 / 8.4（`mysql:8.0`、`mysql:8.4`）、MySQL 5.7.44、MySQL 5.6.51（amd64 のエミュレーション）、MariaDB 10.11 と 11.4（確認日: 2026-11-23）。検査の統合テスト（`TestHiddenObjectsAreAnError`、`TestGlobalSelectAndRoutines`、`TestFullPrivilegesListEverything`）はこの 6 つで通った。ただし 5.6 と MariaDB 11.4 は、`SELECT` だけのアカウントが何を見るかの手作業の確認はしていない（テストの結果だけ）。
  - 実機で見えたこと（`SELECT` だけを持つアカウント。DB にトリガー 1・プロシージャ 1・ファンクション 1・イベント 1 がある）: `information_schema.TRIGGERS` / `ROUTINES` / `EVENTS` は**エラーも警告もなく 0 行**を返す。`SHOW TRIGGERS` は 1044（TRIGGER が要る）。`SHOW CREATE PROCEDURE` / `TRIGGER` / `EVENT` は、存在するものにも存在しないものにも同じ「does not exist」（1305 など）を返し、**権限がないことと無いことを区別できない**。名前を知らないので、名前で当てる方法もない。つまり、列挙されなかったものを別のカタログと突き合わせて見つける方法は無い（`mysql.proc` は 8.x に無い。`mysql.event` などの内部の表を `SELECT` だけのアカウントが読めるかは試していない）。
  - 【判断】検出は**権限の確認**にする。`SHOW GRANTS FOR CURRENT_USER()` を、スナップショットごとに 1 回（結果を覚えて）読み、`*.*` か対象の DB（`_` と `%` を含むパターンに一致する DB を含む）に、列挙に要る権限のどれもなければ、読み出しの前にエラーにする（出力は一時ファイルに置くので、出力ディレクトリには触らない）。要る権限は、トリガーが `TRIGGER`、イベントが `EVENT`、ルーチンが `SHOW_ROUTINE`（8.0.20 以降）/ `CREATE ROUTINE` / `ALTER ROUTINE` / `EXECUTE`。ここに 5.7 と MariaDB の `mysql.proc` への `SELECT` を足す（実機で、この権限だけで一覧に出て本体も読めた）。`ALL PRIVILEGES` はすべてを満たす。**権限が足りないとき、その種類のオブジェクトが DB に 1 つもなくてもエラーにする**: 見えない物の有無は分からないので、これが「黙って落とさない」を守る唯一の方法である。`SELECT` だけのアカウントで、トリガーなどのない DB をダンプしていた利用者は、権限を足すことになる。
  - 【判断】**誤検出を避ける側に倒す**: `SHOW GRANTS` が失敗したとき、知らない書式の行があるとき（TiDB、StarRocks など）、ロールの権限が読めないとき（B-211 の前は、ロールを付与されていれば、ロールの行があるだけで不明として検査を飛ばした。B-211 以後は、有効なロールの権限を足して検査する。下の B-211 の項）は、検査をしないで先へ進む。権限が足りないと言うのは、足りないと確かめられたときだけ。個々のテーブルやルーチンへの権限（`GRANT TRIGGER ON db.t`、`GRANT EXECUTE ON PROCEDURE db.p`）は、全オブジェクトを見せないので数えない。そのため、テーブル単位の `TRIGGER` だけを持つアカウントは、実際には全トリガーを列挙できても、エラーになる（DB 単位で付ければ通る）。
  - 【判断】5.7 と MariaDB では、`*.*`（や `mysql.*`）への `SELECT` は `mysql.proc` への `SELECT` を含む。MariaDB 10.11 の実機で、`GRANT SELECT ON *.*` だけのアカウントが、ルーチンを列挙し本体も読めた（コードレビューの指摘で見つけた。最初の実装は、`mysql.proc` への明示的な権限しか数えず、読み取り専用のバックアップ用アカウントを誤検出した）。そこで、`*.*` と `mysql.*` の `SELECT` / `ALL PRIVILEGES` も `mysql.proc` の `SELECT` として数える。ただしこれを数えるのは、サーバーに `mysql.proc` の表がある（`information_schema.TABLES` で確かめる）ときだけ。8.x には表がなく、`*.*` への `SELECT` ではルーチンが見えないので、数えると黙って落とす側に倒れる（`TestGlobalSelectAndRoutines` が、表のある版は通り、ない版は検査のエラーになることを確かめる）。
  - 【判断】`SHOW GRANTS` を読めない、または読めても形が分からないときは、検査を飛ばすが、**警告を出す**（黙って飛ばさない）。サーバーがその文を拒否した（`MySQLError`。TiDB・StarRocks など）ときと、形が分からないときは、結果を覚えて 1 回だけ警告する。**接続が切れた・タイムアウトした・取り消された**ときは、飛ばさずにエラーを返す（直後の読み出しも同じ理由で失敗し、検査が黙って止まるのを避ける）。`mysql.proc` の表の有無（`hasProcTable`）の問い合わせが失敗したときも、どちらかに決めずにエラーにする（有ると決めると 8.x で `SELECT ON *.*` が通って黙って落ち、無いと決めると 5.7 / MariaDB の読み取り専用アカウントを誤ってエラーにする）。
  - 【確認済み・8.4】ロール経由の権限（2026-11-23。`CREATE ROLE mr; GRANT TRIGGER ON *.* TO mr`、アカウントは `SELECT ON probe.*` と `GRANT mr TO mu` だけ）。`mandatory_roles = 'mr'` で、`activate_all_roles_on_login` が OFF のとき: `CURRENT_ROLE()` は `NONE`、`SHOW GRANTS` は直接の権限と `GRANT `mr`@`%` TO `mu`@`%`` の行で、トリガーは**列挙されない**（ロールが有効でない）。ON のとき: `CURRENT_ROLE()` は `mr`、`SHOW GRANTS` は `GRANT TRIGGER ON *.* ...` を**畳み込んだ上で**、`GRANT mr TO mu` の行も出し、トリガーは列挙される。つまり、どちらでも `GRANT role TO account` の行が出るので、（B-211 の前は）ロールがあれば検査を飛ばす設計（上）で、権限をロール経由で持つアカウントを誤ってエラーにすることはない。「ロールの行が出ないので誤検出する」というレビューの指摘は、この実機の結果で却下した（review ledger R-219）。（B-211 の前は）代わりに、ロールを持つアカウントでは検査が飛ぶので、ロールが無効で見えない物は警告つきで落ちた。B-211 以後は検査が飛ばず、権限の不足のエラーになる。`TestPrivilegesThroughARole` が、8.4 と MariaDB 10.11 で、既定のロールだけで権限を持つアカウントが誤ってエラーにならないことを確かめる。
  - **B-211 の実装（確認済み・2026-12-20）**: ロールの行があるときは検査を飛ばさず、有効なロールの権限を足して検査する（`resolveGrants`、`internal/source/grants_roles.go`）。`SELECT CURRENT_ROLE()` で有効なロールを取る（MySQL 8.0 / 8.4 は `` `r`@`%` `` のコンマ区切り、無いときは `NONE`。MariaDB は有効な 1 つのロール名、無いときは NULL）。MySQL 8 は `SHOW GRANTS FOR CURRENT_USER() USING <ロール>` の行を足し、MariaDB は `SHOW GRANTS FOR <ロール>` を読み、ロールが持つロール（`GRANT r2 TO r1`）もたどる（読んだロールは二度読まない）。ロールの行は権限に数えない。有効でないロールの権限は数えないので、トリガーなどがロールにだけあるアカウントは権限の不足のエラーになる。実機（MySQL 8.0、8.4、MariaDB 10.11、11.4）の `TestPrivilegesThroughAnInactiveRole` で、ロールが有効でない（`CURRENT_ROLE()` が `NONE` / NULL）ときはエラー、`SET DEFAULT ROLE` のあとは列挙でき検査も通ることを確かめた。MariaDB 11.4 の `SHOW GRANTS FOR CURRENT_USER()` は、既定のロールを `SET DEFAULT ROLE `r` FOR `u`@`%`` の行でも出す（`GRANT` で始まらない）ので、この行は権限なしとして読み飛ばす。ロールの名前が読めない・`USING` や `SHOW GRANTS FOR <ロール>` をサーバーが拒否したときは、今までどおり検査を飛ばして警告する。警告は、ロールの権限が読めないとき（`the account has a role, ...`）と、形が分からないときで文言が違う。MySQL 8.4 の実機で、ロールの入れ子（`GRANT r2 TO r1`、`r1` だけが有効、`TRIGGER` は `r2` だけ）を確かめた: `CURRENT_ROLE()` は `r1` だけだが、`SHOW GRANTS ... USING r1` は `r2` の `TRIGGER` を畳み込む。そのため MySQL 8 は入れ子をたどらない。確認していないこと: MariaDB のロールの入れ子の実機（単体テストの偽の `SHOW GRANTS` で確かめた）。
  - 【判断】検査は `--target sqlite` / `postgres` でも効く。これらはトリガーなどを書かないが、列挙させて 1 つずつ「出力しない」と警告している（`readSchema`）ので、見えないものは警告も出ない。
  - 8.x の `EXECUTE`・`ALTER ROUTINE`・`CREATE ROUTINE` は、ルーチンを**列挙させるが本体は見せない**（`SHOW CREATE PROCEDURE` の文が NULL）。これは B-047 の「文が NULL のときのエラー」が拾う。本体まで読めるのは `SHOW_ROUTINE`（8.x）と `mysql.proc` への `SELECT`（5.7、MariaDB）。5.7 と MariaDB も、`EXECUTE` では文が NULL だった。
  - 確認したこと: 上の 6 つのサーバーで、`SELECT` だけのアカウントは 3 種類とも検査のエラーになり（`TestHiddenObjectsAreAnError`）、権限を足すと 1 件読める。管理者（`ALL PRIVILEGES`）は誤検出されない（`TestFullPrivilegesListEverything`）。
  - 確認していないこと: （ロールのアカウントは B-211 で確認した）、TiDB・StarRocks・Doris（`SHOW GRANTS` の書式が違うので、読めなければ検査しない設計。実機では試していない）、`FLUSH PRIVILEGES` 前後の `SHOW GRANTS` のずれ、権限の取り消しと同時のダンプ。
- 【確認済み・8.4】`utf8mb4` に変換できない文字は、エラーも警告もなく `?` になって読まれる（B-118）。**案であり、コードは変えていない**。B-081（14 節。`latin1` の列に入った UTF-8）と B-105（14.9。`latin1` の列に入った `cp932` / `EUC-JP`）は、バイト列の入れ物が `latin1` の列で、読み方の誤りが原因である。これは**列が正しい文字集合で、その文字集合に割り当てのない符号が入っている**場合で、原因が別である（14.9.3 が `ujis` の NEC 13 区で見た `?` と同じ現象を、ほかの文字集合に広げたもの）。
  - 確認日: 2026-11-30。`mysql:8.4`（8.4.13）。5.7、5.6、MariaDB、8.0 では**確かめていない**。
  - 再現手順: `docker run -d -e MYSQL_ROOT_PASSWORD=root mysql:8.4` で起動する。`utf8mb4` の DB に、`id INT PRIMARY KEY, v VARCHAR(20) CHARACTER SET <cs>` の表を文字集合ごとに作る。**`SET NAMES binary; SET sql_mode = '';` のセッションで**、16 進リテラル（`0x8540` など）を入れる（`utf8mb4` のセッションだと、リテラルが変換されて入るので、バイト列を指定できない）。読むときは `SET NAMES utf8mb4` にして、`HEX(CAST(v AS BINARY))`（保存されたバイト列）と `HEX(CONVERT(v USING utf8mb4))`（読んだ値。ダンプの読みと同じ変換）を並べる。
  - 実機で見えたこと（(1)。割り当てのない符号）:

    | 文字集合 | バイト列 | 割り当て | `utf8mb4` で読んだ値 | 往復の比較（下の (3)） |
    | --- | --- | --- | --- | --- |
    | `cp932` | `82A0`、`FA40` | あり（`あ`、`ⅰ`） | `E38182`、`E285B0` | 一致 |
    | `cp932` | `8540` | **なし** | **`3F`（`?`）** | 不一致 |
    | `sjis` | `82A0` | あり | `E38182` | 一致 |
    | `sjis` | `8540`、`FA40` | **なし**（`FA40` は `cp932` では割り当てあり。MySQL の `sjis` の表は `cp932` と違う） | **`3F`** | 不一致 |
    | `ujis` | `A4A2`、`8FA2AF` | あり（`あ`、`U+02D8`） | `E38182`、`CB98` | 一致 |
    | `ujis` | `A9A1` | **なし** | **`3F`** | 不一致 |
    | `gbk` | `B0A1` | あり | `E5958A` | 一致 |
    | `gbk` | `FEFE`、`A2E3` | **なし** | **`3F`** | 不一致 |
    | `big5` | `A440` | あり | `E4B880` | 一致 |
    | `big5` | `F9FE`、`A3E1` | **なし** | **`3F`** | 不一致 |
    | 各文字集合 | `3F`（本物の `?`） | あり | `3F` | 一致 |

    割り当てのない符号は、列にそのまま保存された（`HEX(CAST(v AS BINARY))` が入れたバイト列と同じ）。`INSERT` に警告は出ず、読むときも警告・エラーは出ない（`SHOW WARNINGS` は空）。**読んだ値は本物の `?` と区別がつかない**。
  - 現在のバイナリのダンプ（`mysqldance -o DIR b118`。上の 5 つの表）: データファイルの値は、割り当てのない符号の行が `'?'` になり、本物の `?` の行と同じ文字になった。ログに警告はなく、終了コードは 0。「黙って落とさない」に反する。割り当てのある行（`あ`、`ⅰ`、`˘`、`啊`、`一`）は正しく出た。
  - 実機で見えたこと（(2)。構造が壊れたバイト列）: `cp932` の `0x8130`（2 バイト目が不正）は、`sql_mode = ''` でも保存の時点で切り捨てられ、列には**空の値**が入った（警告 1366 `Incorrect string value: '\x810'`）。`0x41FD` は `0x41`（`A`）だけが入った（警告 1366）。`sql_mode = 'STRICT_ALL_TABLES'` では 1366 のエラーで入らない。つまり、構造が壊れたバイト列は列に入らないので、**読む側の問題にならない**（入れた側が警告を無視した場合の切り捨ては、ダンプより前の話）。`0x8540` を同じセッションで入れても警告は出ず、そのまま入った。この違いが、(1) だけが読みの問題になる理由である。
  - 実機で見えたこと（(3)。検出）: `CONVERT(CONVERT(col USING utf8mb4) USING <文字集合>) COLLATE <文字集合>_bin = col COLLATE <文字集合>_bin` は、割り当てのない符号の行だけ 0 になり、割り当てのある符号と本物の `?` は 1 になった（上の表の最後の列。5 つの文字集合とも）。構造が壊れて切り捨てられた行（`0x8130` → 空、`0x41FD` → `0x41`）は、切り捨て後の値で比べるので 1 になる（検出できないが、これは入れた時点で失われた値）。`COLLATE <文字集合>_bin` を付ける理由は、照合順序が大文字小文字やかなの違いを同じとみなして、割り当てのない符号を `?` と同じに扱うのを避けるため。`NULL` の列は結果も `NULL` になる（`NOT (... <=> col)` で数えるなど、実装で扱う。未確認）。
  - 検出の案と費用:

    | 案 | 内容 | 長所 | 短所 |
    | --- | --- | --- | --- |
    | (a) | 読み出しの `SELECT` に、`CONVERT` の往復の比較（(3)）を列ごとに足す。非 ASCII の文字集合（`latin1` と `ascii` と `utf8mb4` を除く）の列だけに足す。0 の行があればその行でダンプを止める | **ダンプ自身が黙って落とさない**（エラーにできる）。行ごとに、どの表・列・行かを示せる | 下の測定のとおり、サーバーの CPU が 4,000,000 行 × 3 列で約 2.4〜2.6 秒（約 1.8〜1.9 倍）増えた。すべてのダンプが、問題がなくても払う。比べる式を列ごとに `SELECT` に足すので、読み出しの SQL が長くなり、結果の列が増える。文字集合ごとに `COLLATE` の名前が要る |
    | (b) | `CAST(col AS BINARY)` で生のバイトを読み、クライアントで文字集合ごとの表を引いて変換する（B-105 の 14.9.1 と同じ形） | 変換できない符号を、表にないものとしてクライアントがエラーにできる。サーバーの変換（警告なしの `?`、`NULL`）に頼らない。読み出しの SQL は軽くなる（下の測定。サーバー側は基準より速かった） | 表の実装と保守が要る。14.9.2 のとおり、`x/text` の表はサーバーの `ujis` と 382 コード違い、`cp932` の外字（1,880 コード）は Go が未定義で、`sjis`（`cp932` と表が違う）、`gbk`、`big5` ほか全部の表をサーバーと照合するまで、出力が変わる危険がある。Go での復号の費用は測っていない（実装が要る）。`--target mysql` の出力も `CAST` の結果から作るので、全文字集合の列の読み方が変わる |
    | (c) | ダンプは変えず、`check`（13 節）に C12 と同じ形の検査項目（案: C17）を足す。(3) の問い合わせで、割り当てのない符号を含む列を数えて、ダンプの前に知らせる | 読み出しは変わらず、ダンプの速度に影響しない。問題のない利用者は何も払わない。(a) と同じ SQL を使うので、費用は `check` を実行したときだけ（表の全行を読む。C09 と C12 と同じ重さ。4,000,000 行 × 3 列で、3 列を 1 つの問い合わせにまとめて約 3.3 秒、列ごとに分けると約 4.2 秒。下の測定） | **ダンプ自身は止まらない**。`check` を実行しなかった利用者は、気づかずに `?` を出力する。「黙って落とさない」を、ダンプでなく `check` に任せる形になる |

  - 読み出しの速度への影響（(a) と (b)）: `mysql:8.4`、`SET NAMES utf8mb4`、`--quick`（行を溜めない）、結果は `wc -c` に流してサーバーのコンテナの中から読み、ネットワークの影響を除いた。表は `id INT PRIMARY KEY` と、`cp932` の `VARCHAR(60)` が 3 列（日本語と ASCII の混在）と `INT`、**4,000,000 行**（InnoDB、バッファプールに載せてから測定、各 3 回。測定は 2 組。基準の 3 列の読みは 2.6〜3.5 秒の間で揺れた）。

    | 読み | 時間（3 回） | 基準との差 |
    | --- | --- | --- |
    | 基準: `SELECT id,a,b,c,n FROM big_cp932 ORDER BY id` | 1 組目 2.99、3.03、3.48 秒。2 組目 2.95、3.21、3.38 秒。(b) を測った組 2.64、2.65、2.82 秒 | |
    | (a) 3 列ぶんの比較を 3 つの列で足す | 1 組目 5.63、5.67、5.72 秒。2 組目 5.63、5.64、5.66 秒 | 同じ組の中央値の差で **+2.6 秒（1 組目。約 1.9 倍）、+2.4 秒（2 組目。約 1.8 倍）** |
    | (a) 3 列を `AND` で 1 つにまとめた比較を 1 列で足す | 5.56、5.59、5.68 秒 | 3 列の比較と同じ（列を減らしても、変換の費用は変わらない） |
    | (b) `CAST(a AS BINARY)` ほか 3 列 | 2.14、2.15、2.18 秒 | **約 −0.5 秒**（同じ組の基準の中央値 2.65 秒に対して。サーバーが変換しないぶん速い） |
    | (c) 変換なしの全行の走査: `SELECT COUNT(*) FROM big_cp932 WHERE LENGTH(a)+LENGTH(b)+LENGTH(c) < 0`（行を返さない） | 0.83、0.86、0.90 秒 | (c) の基準 |
    | (c1) 3 列を 1 つの問い合わせにまとめる: `SELECT COUNT(*) ... WHERE NOT(比較 a) OR NOT(比較 b) OR NOT(比較 c)` | 3.30、3.30、3.31 秒 | 走査との差 **+2.4 秒**（(a) の増分と同じ。つまり (a) の増分は、変換の CPU の費用） |
    | (c2) 列ごとに 3 つの問い合わせに分ける | 4.21、4.25、4.26 秒（3 つの合計） | 走査との差 +3.4 秒（走査が 3 回に増える） |
    | (c3) 1 つの問い合わせで列ごとの件数: `SELECT SUM(NOT(比較 a)), SUM(NOT(比較 b)), SUM(NOT(比較 c))` | 3.50、3.50、3.50 秒 | 走査との差 +2.6 秒。列ごとの件数が 1 回の走査で出る |
    | 基準（`cp932` の ASCII だけの 1 列。4,000,000 行） | 0.82、0.84、1.17 秒 | |
    | (a) 同じ表の 1 列に比較を足す | 0.94、0.94、0.95 秒 | 約 +0.1 秒（基準 0.82、0.84、1.17 秒の揺れの範囲。ASCII だけの値では変換の費用が小さい） |

    実際のダンプは、`mysqldance -h host.docker.internal -P 33071 b118big`（`--jobs` は既定の 1）で、`big_cp932` が 4,000,000 行・450,611,678 バイトを **5.09 秒**、ASCII だけの 1 列の表が 4,000,000 行・137,460,931 バイトを 2.36 秒で出力した。ダンプは `SELECT` だけの読み（2.6〜3.5 秒）より長く、クライアントの処理が支配的に見える。そのため、(a) の増分（サーバーで +2.4〜2.6 秒）が、ダンプの時間に**丸ごと乗るのではなく、重なって隠れる部分がありうる**（重なりは測っていない）。ダンプの全体の時間は (a) を実装しないと測れない（今回は測っていない）。増分がそのまま乗るとして上限を置くと、5.09 秒が約 7.5〜7.7 秒（+47〜+51%）になる。
  - 【判断（案・改めた）】検出の案の比較から出した最初の案（最終の案は、下の「救済を、ダンプの既定の動作にする」）: **(c) を先に採る**: `check` に項目（C17）を足し、README に「`utf8mb4` に変換できない符号が `?` になることがある。`check` で調べられる」と書く。理由: (a) は全ダンプが、問題がなくても、非 ASCII の文字集合の列があれば読みの費用が約 1.8〜1.9 倍になる（4,000,000 行 × 3 列の `SELECT` で +2.4〜2.6 秒。ダンプ全体での増え方は上のとおり未測定）。しかも、対象は `cp932` / `sjis` / `ujis` / `gbk` / `big5` など、割り当てのない符号が入りうる**一部の旧式の文字集合の列**で、多くの利用者は持たない。(b) は、14.9.2 の表の差（382 コード、外字）が、出力の中身を変えるので、B-081 の `--latin1-as-utf8` の実装（B-125 から B-128）を待って、同じ表の仕組みで扱うのがよい。(c) の費用は上の (c1)〜(c3) のとおり、変換した列の数にほぼ比例して増える（ASCII だけの値は小さい）。列ごとの件数が要る（報告に表・列を挙げる）ので、**(c3) の形（1 回の走査で列ごとの `SUM`）**が、費用（3.5 秒）と情報の両方でよい。1 本の問い合わせの `OR` (c1)（3.3 秒）は、どの列かが分からず、見つけたあとで列ごとに調べ直す形になる。問題のある行がある表で (c1) を測り直しても、時間は変わらなかった（3.30〜3.35 秒）。1 件だけ入れた `0x8540` を、(c1) は 1 行、(c3) は 0、1、0 と数えた。**ただし (c) はダンプを止めないので、「黙って落とさない」を完全には守れない**。ダンプ自身が止まる動作が要るなら、(a) を `--strict-charset` のような**オプトインの指定**で足す案があった。**ただし、救済（次の項目）で、値を `?` にせず元のバイト列で出せると分かったので、止める方でなく救済する方を既定にする案に改める**。
  - 【確認済み・8.4】救済: 元のバイト列を文字集合つきの 16 進リテラルで出せば、そのまま復元できる（2026-11-30）。
    - 復元側: `SET NAMES utf8mb4; SET SESSION sql_mode = 'STRICT_ALL_TABLES,NO_ENGINE_SUBSTITUTION';`（ダンプのヘッダーと同じ形のセッション）で、`INSERT INTO t_cp932 VALUES (3,_cp932 X'8540','...')` のように、割り当てのない符号の値だけ `_<文字集合> X'...'` で書き、ほかの行は今までどおりの文字で書いた。`cp932`（`8540`）、`sjis`（`8540`、`FA40`）、`ujis`（`A9A1`）、`gbk`（`FEFE`、`A2E3`）、`big5`（`F9FE`、`A3E1`）の 5 つとも、警告なしで入り、復元した表を元の表と `CAST(v AS BINARY)` で比べると、差は 0 行だった（本物の `?` の行と、割り当てのある行も同じ）。`CONVERT(... USING ...)` を介さないので、サーバーの変換の表に依存しない。
    - 読み出し側: `CASE WHEN CONVERT(CONVERT(v USING utf8mb4) USING cp932) COLLATE cp932_bin = v COLLATE cp932_bin THEN NULL ELSE HEX(CAST(v AS BINARY)) END` を `SELECT` に足すと、往復できない行だけ生のバイト列が返り、ほかの行は `NULL` になった（`cp932` の 4 行で確認。`v` が `NULL` の行は、`v_raw` も `NULL` になるので、`v` が `NULL` でないのに `v_raw` が `NULL` でないときだけ生のバイト列を使う、という判断になる）。
  - 【判断（案）】救済を、ダンプの既定の動作にする（`--target mysql`）。
    - 往復できない値は、その値だけ `_<文字集合> X'...'` で出す。ほかの値と行は今までどおり（出力の形が変わるのは、この値を持つ行だけ）。判定は値のバイト列だけで決まるので、決定性と差分の局所性は保たれる（`INSERT` の区切りは行の内容で決める、という不変条件のとおり）。
    - 自動にする理由: 今の出力は `?` で値が壊れているので、元のバイト列に戻る方向の変更は、利用者の不利益にならない。指定制（`--strict-charset`）にすると、指定を知らない利用者は、黙って壊れた出力を受け取り続ける。この案の採用で、上の「(a) をオプトインの指定で足す」案は不要になる。
    - 黙って変えない: ログに、表・列・件数（と、文字集合）を 1 行出す。README の「出力の形式」の節に、この形式を書く。
    - `--target sqlite` / `postgres`: この形で書く手段がない。既定は、表・列・行のキーを示して**エラーで止まる**（`?` に置き換えて続けない）。利用者が明示する指定（名前は実装時に決める）で、`?`（または `U+FFFD`）に置き換えて続けられる。置き換えた件数は警告に出す。
    - 費用: 対象の列は、割り当てのない符号がありうる文字集合（`cp932`、`sjis`、`ujis`、`gbk`、`big5` など。一覧は実装時に、サーバーの全文字集合で往復の確認をして決める）の列だけ。上の (a) の測定のとおり、`SELECT` にサーバーの変換の CPU が約 +2.4 秒（4,000,000 行 × 3 列）かかる。ASCII だけの値の列では小さい。ほかの文字集合の列（`utf8mb4`、`latin1` など）と、列のない表は、読み出しの SQL を変えない。
    - `check`（C17）は、救済をしても残す。ダンプが自動で救済すること、救済された値の件数、`--target sqlite` / `postgres` で止まる表を、事前に知らせる。
    - 実装の分け方（案）: (1) 読み出し: 対象の列に判定の式を足し、行に生のバイト列を持たせる。(2) `--target mysql` の書き出し: 値のリテラル化で、生のバイト列があれば `_<文字集合> X'...'` を出す。(3) `--target sqlite` / `postgres` のエラーと、置き換えの指定。(4) `check` の C17。マスク（`--mask-rules`）の対象の列は、生のバイト列に対して規則が効くかを、(1) で決める（未確認）。
  - 確認していないこと: 8.0、5.7、5.6、MariaDB での挙動（8.4 と同じと推測しているだけで、「Tested」にしてはならない。特に MariaDB は文字集合の表が違いうる）。`latin1` の全 256 バイトに割り当てがあるか（そうだと推測して、(a) の対象から外した）。`euckr`、`gb2312`、`gb18030`、`big5` 以外の中国語・韓国語の文字集合、`tis620`、`cp1250` などの 1 バイトの文字集合（割り当てのないバイトがありうる）。`TEXT`、`ENUM`、`SET`、`CHAR`、生成列の値、`DEFAULT` やコメントの中の同じ符号。(a) をダンプに実装したときの全体の時間と、ストレージ（バッファプール外）から読む場合の影響。`--jobs` が 2 以上のとき。(b) の Go での復号の費用。(c) の費用を C09・C12 の問い合わせと比べていないこと（「同じ重さ」は、どれも全行を読む、という意味の見積もり）。(c) の測定は `SELECT` と同じ 8.4 のコンテナ 1 つ、バッファプールに載せた状態での値で、`check` の実装では 1 つの接続で複数の表を順に読む。`NULL` の列の比較の書き方。`utf8mb3`・`ucs2`・`utf16`・`utf32` の列（Unicode の文字集合なので、割り当てのない符号は起きないと推測しているだけ）。
  - 【実装・確認済み・8.4.13】読み出しの救済（B-233、2026-11-30）。上の「(1) 読み出し」を実装した。出力は変えない（書き出しは B-234、B-235）。
    - 対象の文字集合の一覧（`internal/source/charset.go` の `unassignedCodeCharsets`）: `information_schema.CHARACTER_SETS` の 41 件のうち `binary` を除く 40 件で、`VARBINARY` の候補（1 バイトの 256 通り、2 バイトの 0x0100〜0xFFFF、3 バイトの 0x8F0000〜0x8FFFFF）を `CONVERT(b USING <文字集合>)` で文字にし、`CONVERT(CONVERT(v USING utf8mb4) USING <文字集合>)` で戻して、元のバイト列と一致しない符号があるかを調べた（`gb18030` の 4 バイトは別に、0x81308130〜0xFE39FE39 の 1,587,600 通りを調べた）。**往復しない符号があった 22 件**が対象: `armscii8`、`big5`、`cp1250`、`cp1251`、`cp1256`、`cp1257`、`cp932`、`dec8`、`eucjpms`、`euckr`、`gb18030`、`gb2312`、`gbk`、`geostd8`、`greek`、`hebrew`、`hp8`、`sjis`、`swe7`、`tis620`、`ucs2`、`ujis`。**往復に問題がなかった 18 件**（読み出しの SQL を変えない）: `ascii`、`cp850`、`cp852`、`cp866`、`keybcs2`、`koi8r`、`koi8u`、`latin1`、`latin2`、`latin5`、`latin7`、`macce`、`macroman`、`utf16`、`utf16le`、`utf32`、`utf8mb3`、`utf8mb4`。上の「確認していないこと」にあった `latin1`（全 256 バイトに割り当てがある）、`utf8mb3`・`utf16`・`utf32`、`tis620`・`cp1250` などの 1 バイトの文字集合、`euckr`・`gb2312`・`gb18030` は、これで確認した。
    - 往復しない符号の種類（どれも対象にする。判定は往復の一致だけで、種類は見ない）: (1) `?`（0x3F）になるもの（`cp932` の `8540`、`euckr` の `A2E8`、`swe7` の `7F` など）。(2) `U+FFFD` になり、戻すと別のコードになるもの（`tis620` の `A0` は戻すと `FF`）。(3) `utf8mb4` への変換が `NULL` になるもの（`ucs2` の `D800`。サーバーの `NULL` は `=` が真にならないので、判定の式の `ELSE` に入り、元のバイト列が返る）。(4) 割り当ては別の文字（のコード）に写り、戻すと元のコードにならないもの（`ujis` の `A1C0` は `U+005C` を経て `5C` になる。`cp932` の `ED40`、`8790` など NEC の重複する符号）。数は、`?` になる符号（`?` 以外の符号で、`utf8mb4` への変換が `?` になるもの）が `cp932` 1,676、`sjis` 4,401、`ujis` 2,846、`eucjpms` 2,657、`gbk` 2,149、`euckr` 5,380、`gb2312` 733、`big5` 256、1 バイトの文字集合は `swe7` 129、`geostd8` 41、`hebrew` 36、`dec8` 14、`cp1257` 12、`cp1256` 8、`greek` 6、`cp1250` 5、`cp1251` と `hp8` 1。`gb18030` の 4 バイトは、1,587,600 通りのうち 499,604 が往復しなかった（割り当ての範囲の外が多いと見ているが、内訳は調べていない）。
    - 読み出し: 対象の文字集合の列の次に、`CASE WHEN CONVERT(CONVERT(v USING utf8mb4) USING <cs>) COLLATE <cs>_bin = v COLLATE <cs>_bin THEN NULL ELSE HEX(CAST(v AS BINARY)) END` を別名なしで足す（別名があると、列と同じ名前の別名が `ORDER BY` に拾われうる。`eachRowOf` は位置で読む）。`v` が `NULL` の行は `NULL` になる。`<cs>_bin` は 40 件のどれにもある（`binary` を除く）。文字集合名は一覧の固定の名前で、利用者の入力は混ざらない。値が `NULL` でなく、この式が `NULL` でないときだけ、`sqlvalue.Value` が原文（`Original()`）を持つ。値そのもの（`Bytes()`、`Literal()`）は今までどおり（`?` など）。ソートの退避（`encodeRow` / `decodeRow`）は、対象の文字集合の列だけ、`NULL` でない値の後ろに原文の有無を 1 つ足す。
    - 判定の列の分離（B-278、2026-12-24）: 上の式の前に、`CASE WHEN v IS NULL OR <往復の比較> THEN 0 ELSE 1 END` の列を足した。MariaDB（10.11、11.4）は `max_allowed_packet` を超える `HEX` を `NULL`（警告 1301）にするので、`HEX` の `NULL` は「往復できる」を意味しない。判定が 1 で `HEX` が `NULL` の値は、`--target mysql` では表と列を示すエラー、`sqlite` / `postgres` ではほかの往復できない値と同じに扱う。`CONVERT` の結果は `max_allowed_packet` を超えても `NULL` にならないことを、MariaDB 10.11 で確かめた（16 MiB の設定で 30 MB）。統合テスト `TestHexOverMaxAllowedPacketOnAServer` は、utf8mb4 にすると `max_allowed_packet` の 1.2 倍になる往復できる値が文字列のまま出ることを、10.11 と 11.4 で確かめる。
    - 判定の列を 1 列に（B-238、2026-12-24）: 上の 2 列は往復の比較を 2 回実行していたので、`CASE WHEN v IS NULL OR <往復の比較> THEN NULL ELSE COALESCE(HEX(CAST(v AS BINARY)), '-') END` の 1 列にした。`-` は 16 進に現れないので、`NULL`（往復できるか値が `NULL`）、原文の 16 進、`HEX` が作れない（B-278）を 1 列で区別できる。出力は変えない。B-233 の「+31%」は 2 列にする前の値で、B-278 の後（変更前）は測り直した下の値。
      - ダンプ全体の時間（`mysql:8.4`（8.4.13）。`b238.big_cp932`: `id INT PRIMARY KEY`、`cp932` の `VARCHAR(60)` 3 列（日本語と ASCII の混在 2 列、ASCII だけ 1 列）、`INT`。4,000,000 行、InnoDB。B-233 の表を作り直したもので、データは同じでない（出力は 429,463,128 バイト）。`--jobs` は既定の 1、開発用コンテナから `host.docker.internal` の TCP、出力先は tmpfs。温め 1 回ずつの後、順を入れ替えながら各 3 回）: 変更前（`origin/main` の 2 列）8.44、8.35、8.15 秒（平均 8.31）。変更後（1 列）7.93、7.72、7.47 秒（平均 7.71）。判定なし（`hasUnassignedCodes` を常に偽にした一時ビルド）7.40、7.37、7.36 秒（平均 7.38）。判定なしに対して、変更前は +12.6%、変更後は +4.5%。変更後は変更前より短いので、コードを変えた。
      - 出力は、4,000,000 行のダンプで 3 つの実行ファイルの全ファイルが一致した（この表に往復できない値はない）。往復できない値、混ざった値、`NULL`、空文字列、本物の `?` を入れた表（キーありとキーなし）でも、変更前と変更後は全ファイルが一致した。
      - 確認（2026-12-24）: `task test:integration`、`test:integration:mariadb`、`mysql57`、`mysql56`、`mysql55`、`mysql9` がすべて通った。`TestHexOverMaxAllowedPacketOnAServer` は、`NOT NULL` の列で止まる場合を足して、MariaDB 10.11 と 11.4 で通った（skip ではない）。1 回目は、`check` の走査の回数を古い SQL の文字列で数える 2 件（`TestInspectUnassignedCodesAreCounted`、`TestInspectUnassignedCodesWithASelectOnlyAccount`）が 6 つのタスクすべてで失敗し、テストの目印を直して通した。
    - 確認（8.4.13、`TestUnassignedCodesAreReadAsOriginalBytes`）: `cp932`（`8540`）、`sjis`（`8540`）、`ujis`（`A9A1`）、`gbk`（`FEFE`）、`big5`（`F9FE`）の列で、往復できない値と、`61<符号>62` のように混ざった値だけが原文を持ち、割り当てのある文字、本物の `?`、空文字列、`NULL` は持たない。`latin1` と `utf8mb4` の列は持たない。`VARCHAR` と `TEXT` の両方。キーのない表（ソートを通る）でも原文が残る。
    - ダンプ全体の時間（`b233big.big_cp932`: `id INT PRIMARY KEY`、`cp932` の `VARCHAR(60)` 3 列（日本語と ASCII の混在 2 列、ASCII だけ 1 列）、`INT`。4,000,000 行、InnoDB、`mysql:8.4.13`、`--jobs` は既定の 1、ダンプは同じホストのコンテナへ TCP、各 3 回。出力は 439,696,857 バイト）: 実装の前 5.84、5.89、5.74 秒（平均 5.82）、実装の後 7.69、7.64、7.46 秒（平均 7.60）で、**+31%**。**基準より 25% を超えた**。出力は、実装の前後で `diff -r` が差なしで、バイト単位で変わらない。増え分はほぼサーバー側（同じ `SELECT` を `mysql --quick` でコンテナの中から読むと、基準 2.37〜2.39 秒、判定の式を足すと 4.10〜4.20 秒で、+1.8 秒。ダンプの増え分は +1.8 秒）で、クライアントの追加の費用（列の数の増加、16 進の復号）は小さい。
    - ASCII だけの値の変換を飛ばす案を試した（上の 25% の超過への対策）。(i) `CHAR_LENGTH(v) = LENGTH(v)` で飛ばす案は、**正しくない**: 1 バイトの文字集合ではいつも等しくなり、`cp1250` の `81` などの割り当てのない 1 バイトを見逃す。測ると、混在の 3 列で 4.43〜4.48 秒（判定だけの 4.10〜4.20 より遅い）。(ii) 正しい ASCII の判定 `CAST(CONVERT(v USING ascii) AS BINARY) = CAST(v AS BINARY)` で飛ばす案は、混在の 3 列で 5.70〜5.75 秒（遅い）。ASCII だけの 1 列でも、判定だけ 1.17〜1.23 秒、(ii) が 1.21〜1.23 秒で、飛ばしても速くならなかった（基準 0.87〜1.01 秒）。ASCII の判定の費用が、省ける変換の費用と同じ程度なので、**この案は採らない**。25% の超過は、そのまま残る。この費用を下げる別の手（対象の列を利用者が外す指定など）は、別件。
    - ほかのサーバー（2026-11-30）: 同じ SQL が通り、`TestUnassignedCodesAreReadAsOriginalBytes`（`cp932`、`sjis`、`ujis`、`gbk`、`big5` の固定の符号）と `TestUnassignedCodesThroughTheSort`、`TestTableInfoCharacterSets` が通った: MySQL 8.0（`task test:integration`。全体）、MariaDB 10.11.19 と 11.4.13、MySQL 5.7.44、MySQL 5.6.51（この 4 つは `internal/source` のパッケージ全体を、手で起動した同じ設定のコンテナで。`task test:integration:mariadb` などの全体は、MariaDB 10.11 で `internal/dump` と `internal/scanrun` の 3 件が、B-233 の前の `origin/main` でも同じに失敗するので、通っていない。B-239。`task test:integration:mysql57`、`task test:integration:mysql56` も、`internal/source` は通り、`internal/dump` と `internal/scanrun` の失敗（5.7 は `TestSQLiteRoundTrip`、5.6 は `JSON` や生成列を作れないテスト）が残る。5.7 の `TestSQLiteRoundTrip` は `origin/main` でも同じに失敗する。5.6 の失敗は B-233 が変えていないテストで、構文エラー。B-240）。**文字集合の一覧と、固定の符号が「割り当てなし」であることは 8.4 だけで決めた**。ほかのサーバーでは、固定の符号のテストが通ったこと（値が `?` になり、原文が返ること）までを確認していて、全文字集合の往復の確認を繰り返してはいない。MariaDB の文字集合の表が違いうる点は、残る。
    - 確認していない: `ENUM`、`SET` の列（対象の文字集合なら、同じ式が付く。値の確認はしていない）。`--jobs` が 2 以上のとき。
    - 文字集合つきの 16 進リテラルでの復元（B-234、2026-11-30）: `--target mysql` は、原文を持つ値を `_cp932 X'8540'` の形で出す。`TestUnassignedCodesRoundTrip`（`cp932`、`sjis`、`ujis`、`gbk`、`big5` の固定の符号。キーのある表とない表。ダンプして同じサーバーに復元し、`CAST(col AS BINARY)` が元と一致し、`INFO` のログが値を含まないこと）が、MySQL 8.0、8.4（`task test:integration`）、MariaDB 10.11 と 11.4（`task test:integration:mariadb`）、MySQL 5.7.44、5.6.51（`task test:integration:mysql57`、`mysql56`）で通った（この 1 件だけを `TESTFLAGS` で選んだ。各タスクの全体は B-239 / B-240 の失敗が残る）。README の「Compatibility」は変えていない。
- 【差異あり】MySQL 9.x と 8.4 の差異（B-135。確認日: 2026-11-30。コードは変えていない）。**`VECTOR` 型の列だけが往復できない**。それ以外は 8.4 と同じ。`--target mysql` は B-242 で対応した（下の「対応」）。
  - 確認した版: `mysql:9`（`SELECT VERSION()` は **9.7.4**。イメージの digest は `sha256:1f2ca53a9e94ff9f1f313099fa7dc7fb2f72e180ca5b2ef83574031e451bbbf1`）。比較用は `mysql:8.4`（8.4.13。`sha256:a81d043930e51745522bd5c430961cf8286f0a23f0a9a2a6e0108f7ea71b0902`）。`mysql:9` のタグは動く（新しい 9.x が出れば指す版が変わる）ので、版が変われば結果も変わりうる。9.7.4 以外の 9.x（9.0〜9.6 など）は確認していない。
  - `dialect` の全クエリと `SHOW CREATE`: 同じ DB（整数、`VARCHAR`、`BLOB` / `VARBINARY` / `BIT`、`FLOAT` / `DOUBLE`、`DECIMAL`、`JSON`、`TIMESTAMP ... ON UPDATE`、生成列、式の既定値、`INVISIBLE` 列、降順・接頭辞インデックス、外部キー、`CHECK`、2 段のビューに、`VECTOR(3)` と `VECTOR` の列を持つ表 2 つを足したもの）を 9.7.4 と 8.4.13 に作り、`dialect.go` の `mysql8` の全クエリ（`tables`、`columns`、`uniqueKeys`、`viewDeps`、`defColumns`、`defIndexes`、`defForeignKeys`、`defChecks`）と同じ SQL、`SHOW CREATE DATABASE` / `TABLE` / `VIEW`、セッション設定（`show_create_table_verbosity = 0` を含む）の結果を `diff` で比べた（クエリは手で写して mysql クライアントで流した。コードの経路は次の統合テストで通した）。`VECTOR` の表（8.4 にはない）を除いて、**差はなかった**。`VECTOR` の列は `DATA_TYPE = vector`、`COLUMN_TYPE = vector(3)`、`SHOW CREATE TABLE` は `` `v` vector(3) DEFAULT NULL ``。次元を書かない `VECTOR` は `vector(2048)` になる。
  - 既存の統合テスト: `MYSQLDANCE_TEST_DSN` を 9.7.4、`MYSQLDANCE_TEST_RESTORE_DSN` を 8.4.13、`MYSQLDANCE_TEST_PG_DSN` を PostgreSQL 17 にして `go test -p 1 -count=1 ./...` を実行した（`task test:integration` のタスクは 9.x 用がないので、コンテナを手で起動した）。新しいコンテナでの 1 回目は**全パッケージが通った**（失敗 0）。skip は 20 件で、MariaDB / 5.7 / 5.6 専用のテスト、`mysql` クライアントのテスト（`MYSQLDANCE_TEST_CONTAINER` が空）、ヘルパープロセス、大きい表のテストなど（skip の理由は個別には調べていない）。`mysql` クライアントのテスト（`TestMySQLRestoreWithClient`、`TestMySQLClientFailureIsReported`）は、`MYSQLDANCE_TEST_CONTAINER` を 9.7.4 のコンテナにして別に実行し、通った。同じコンテナで 2 回目を実行すると、`TestPostgresForeignKeysBetweenDatabases` と `TestPostgresSchemaNameForReservedDatabase` が失敗したが、1 回目の PostgreSQL の残り（`relation "child" already exists`）によるもので、9.x とは関係ない。
  - `--target mysql` の往復（`VECTOR` なし）: 上の DB から `VECTOR` の表を除いた分を 9.7.4 でダンプし、新しい `mysql:9` に `mysql` クライアントで復元した。元と復元後を `mysqldump --hex-blob --skip-extended-insert` で比べると、行とスキーマは一致した。差はビューの `character_set_client` などの作成時のメタデータ（`mysqldump` を流したときの接続の値）だけ。fixture は latin1 の接続で流したため、`'héllo'` は二重にエンコードされた形で入っている（往復では一致した。UTF-8 の文字列の往復の確認にはならない）。
  - `VECTOR`（`--target mysql`。B-135 の時点）: 値は**バイナリの文字列のまま**、`_binary` も 16 進もなしの文字列リテラルとして書かれる（`INSERT INTO `vec` VALUES (1,'\0\0�?\0\0 @\0\0`@')`）。復元は `ERROR 6136 (HY000): Value of type 'string, size: 12' cannot be converted to 'vector' type.` で失敗し、`INSERT` 全体が入らない（`vec` は 0 行。ほかの表は入る）。`docker-entrypoint-initdb.d` での復元は試していない（同じ `mysql` クライアントなので、同じ文で止まるはず）。元の値を、`INSERT INTO vec VALUES (1, 0x0000C03F0000204000006040), ...` のように **16 進リテラルで入れると、`HEX(v)` と `VECTOR_TO_STRING(v)` が元と一致した**。対応するなら、`vector` の列は 16 進リテラルで出す（`BLOB` と同じ）。
  - `VECTOR`（`--target sqlite` / `postgres`）: スキーマを書く段階で `column type "vector(3)" has no SQLite counterpart`（PostgreSQL は `has no PostgreSQL counterpart`）のエラーで止まる。黙って落とさず、「置き換えられない型」の方針（上の 322 行目）どおり。
  - 確認していない: 9.7.4 以外の 9.x、9.x から 8.4 や MariaDB への復元、`VECTOR` の列を持つ表のマスクと `mysqldance check`、9.x で増えたほかの機能。
  - 対応（B-242。確認日: 2026-12-23）: `sqlvalue.Literal` が型名 `VECTOR` の値を 16 進リテラルで出し、`scan` は `VECTOR` の列を読まない。`task test:integration:mysql9`（`mysql:9.7.4` に固定。普段の `task test:integration` と CI には含めない）が全パッケージを実行し、`VECTOR(3)`、次元を書かない `VECTOR`、`NULL`、キーのない表の往復（`HEX(v)` が一致）と、`sqlite` / `postgres` のエラーを確かめる。このとき、9.7.4 の `mysql` クライアントはローカルコマンドを既定で無効にし（`\!` の確認のテストは 9.x だけ `--commands --system-command=ON` を付ける）、サーバーには `MD5()` がない（テストは `SHA2` に変えた）ことが分かった。長さ 0 の `VECTOR`（行のある表に `NOT NULL` の列を足すとできる）は `''` で出るが、9.7.4 は `''` も `X''` も `ERROR 6136` で拒否するので復元できない（リテラルで書く方法がない。以前の出力も `''`）。`C01` は 9.7.4 だけ `ok`。README の互換性の表の 9.7.4 は、`--target mysql` が `Tested`、`sqlite` / `postgres` が `Conditional`。
- 【確認済み・案あり】PostgreSQL 向けの接頭辞インデックス（B-142。確認日: 2026-12-01。コードは変えていない）。**今の出力（接頭辞インデックスを列全体の btree にして警告する）は、値が大きいと復元が止まる**。非 UNIQUE は `hash` インデックス、UNIQUE は式の `CREATE UNIQUE INDEX` にする案を推す。実装は別項目。
  - 確かめ方: Docker の `mysql:8.4`（8.4.13）と `postgres:17`（17.12）。MySQL に DB `pfx` を作り、表ごとに 1 行（`id INT PRIMARY KEY`、`body LONGTEXT` または `LONGBLOB`、`KEY k (body(100))`）を入れた。`TEXT` は 64KB までなので `LONGTEXT` にした。値は、圧縮が効かない値（`MD5(RAND())` の連結の 16 進文字列。BLOB は同じ文字列を `UNHEX`）と、圧縮が効く値（`REPEAT('a', n)`）。`mysqldance --target postgres` で出力し、空の DB に `psql`（`ON_ERROR_STOP` なし）でファイルを順に流して、表ごとの行数を見た。同じ出力を `--target sqlite` でも作り、Python の `sqlite3`（SQLite 3.46.1）に `executescript` で流した。測定のスクリプトはリポジトリに入れない。再現に要る SQL は次のとおり。

    ```sql
    -- MySQL: 圧縮が効かない値の表（N 文字）。BLOB は LONGBLOB と UNHEX(<2N 文字の同じ式>)。圧縮が効く値は REPEAT('a', N)
    SET SESSION cte_max_recursion_depth = 1000000; SET SESSION group_concat_max_len = 1000000000;
    CREATE TABLE r_N (id INT PRIMARY KEY, body LONGTEXT, KEY k (body(100)));
    INSERT INTO r_N VALUES (1, (SELECT LEFT(GROUP_CONCAT(MD5(RAND()) SEPARATOR ''), N)
      FROM (WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM s WHERE i < N / 32 + 1) SELECT i FROM s) q));
    -- PostgreSQL: 1 つの値の大きさの上限（N を二分探索）。bytea は decode(repeat('61', N), 'hex') と decode(left(<16 進>, 2 * N), 'hex')
    CREATE TABLE t (id int PRIMARY KEY, body text); CREATE INDEX t_body ON t (body);
    INSERT INTO t VALUES (1, left((SELECT string_agg(md5(random()::text || g), '') FROM generate_series(1, N / 32 + 1) g), N));
    INSERT INTO t VALUES (1, repeat('a', N));
    -- 式インデックス: CREATE INDEX ... ON t (left(body, 100)) / ON t (substring(raw FROM 1 FOR 100))。UNIQUE は CREATE UNIQUE INDEX
    -- hash: CREATE INDEX ... ON t USING hash (body)
    ```

  - **今の出力は、どの大きさから復元が失敗するか**（単独の列の btree、1 行。PostgreSQL の btree は 1 つの索引行を約 2,704 バイトまでに制限する）。`text` と `bytea` で同じ値だった（`text` は ASCII なので文字数とバイト数が同じ）:

    | 値 | 通る最大 | 失敗する最小 | エラー |
    | --- | --- | --- | --- |
    | 圧縮が効かない | 2,692 | 2,693 | 最小の失敗（2,693）と 3,000 は `index row size 2712 exceeds btree version 4 maximum 2704 for index "..."`（3,000 は `3016`）。10,000 以上は `index row requires N bytes, maximum size is 8191` |
    | 圧縮が効く（`'a'` の繰り返し） | 234,510 | 234,511 | 同じ `2712 exceeds ... 2704`。1,000,000 は `index row requires 11464 bytes, maximum size is 8191` |

    失敗した最小の大きさは、単調と仮定した二分探索で決めた（100,000 は通り、1,000,000 は失敗の標本とは合う）。値の大きさだけでなく中身で変わる（圧縮後の大きさで決まる）ので、**データを見ずに、ダンプの時点で安全かは決められない**。
  - **今の出力の復元**（15 表、各 1 行。インデックスは `CREATE INDEX` としてスキーマファイル（`pfx.00-schema.sql`）にあり、データより前に作られる）: 通った表は `r_2000`、`r_2692`、`a_100000`、`a_234510`、`b_2692`、`small`。**失敗した表は 9 つ**で、`r_2693`、`r_3000`、`r_100000`、`r_4000000`、`a_234511`、`a_1000000`、`a_4000000`、`b_2693`、`b_100000`（行数 0。ほかの表の復元は続いた）。失敗は復元時の `INSERT` のエラーで、握りつぶされない。PostgreSQL の文は全体で成否が決まるので、`INSERT` 1 文（既定で最大 1,000 行）のうち 1 行の値が大きいだけで、その文の全行が入らない。ダンプ時の警告（`index k covers a column prefix; the whole column is indexed`）は、復元が止まりうることを言っていない。
  - **UNIQUE の向き**（MySQL 8.4 の `UNIQUE KEY (body(100))` と、PostgreSQL の 2 つの形。1 つ目の行を入れてから 2 つ目を入れる）:

    | 2 つの値 | MySQL 接頭辞 100（`0900_ai_ci`） | PG 列全体の `UNIQUE` | PG `UNIQUE INDEX (left(body, 100))` |
    | --- | --- | --- | --- |
    | 先頭 100 文字が同じで、101 文字目から違う | 拒否 | **受け付ける** | 拒否 |
    | 100 文字目だけ大文字小文字が違う | 拒否 | 受け付ける | 受け付ける |
    | 100 文字目だけアクセントが違う | 拒否 | 受け付ける | 受け付ける |
    | 100 文字目で違う | 受け付ける | 受け付ける | 受け付ける |
    | 多バイト文字（`あ`）100 個が同じで、101 文字目から違う / 100 文字目で違う | 拒否 / 受け付ける | 受け付ける / 受け付ける | 拒否 / 受け付ける |
    | 末尾の空白だけ違う（`'a'` と `'a '`） | `0900_ai_ci` は受け付ける、`general_ci` と `bin` は拒否 | 受け付ける | 受け付ける |

    MySQL の接頭辞の長さは、文字列型では文字数、BLOB ではバイト数だった（`bytea` の `UNIQUE INDEX (substring(body FROM 1 FOR 100))` も同じ向き。先頭 100 バイトが同じなら拒否、100 バイト目で違えば受け付ける）。`general_ci` と `bin` の列でも、先頭 100 文字が同じ組は拒否した。**MySQL が通して PostgreSQL が拒む組は、試した中になかった**。列全体の `UNIQUE` は、MySQL が拒む組を全部受け付ける（弱い）。式の `UNIQUE INDEX` は、先頭 n 文字が**バイトで**同じ組だけ拒み、照合順序で等しい組（大文字小文字、アクセント、`PAD SPACE` の末尾の空白）は拒めない。先頭 n 文字がバイトで同じなら、どの MySQL の照合順序でも等しいので、式の `UNIQUE` が拒む組は MySQL も拒んだ組の一部で、MySQL のデータの復元は止めない。逆向きが起きうるのは、ダンプが別の値を同じ値にする場合（`--replace-unmappable` の `?`、マスクの `fixed` など）。これは接頭辞と関係なく列全体の `UNIQUE` でも起きるので、今回は調べていない。
  - **式インデックス**（`left(col, n)`、バイナリ型は `substring(col FROM 1 FOR n)`）:
    - 出力のスキーマの `CREATE INDEX ... ("body")` 15 本をこの形に書き換えて、同じデータを復元すると、**エラー 0 で 15 表すべての行が入った**（今の出力で失敗した 9 表を含む）。
    - **`WHERE body = x` には使われない**（20,000 行の表。列全体のインデックスは `Index Scan`、`left(body, 100)` のインデックスだけだと `Seq Scan`）。問い合わせに `left(body, 100) = left(x, 100) AND body = x` を足したときだけ使われた。MySQL の接頭辞インデックスは `WHERE body = x` をそのまま速くするので、**意味は同じでも使われ方が違う**。
    - **式にしても、`n` が大きいと同じ上限に当たる**。ランダムな文字で、通る最大の `n`: 1 バイト文字 2,692、2 バイト文字 1,346、3 バイト文字 897、4 バイト文字 673（`n` × 文字の最大バイト幅が 2,692 まで）。MySQL の接頭辞は、`utf8mb4` で 768 文字、BLOB で 3,072 バイトまで作れる（`body(769)` と `body(3073)` は `ERROR 1071 ... max key length is 3072 bytes`）ので、`utf8mb4` の 674 文字以上、BLOB の 2,693 バイト以上は、式にしても失敗しうる。
    - 複数列のインデックスは上限が下がる（索引行の合計で決まる。通常の `text` 列 2〜3 本で測った。式や接頭辞の列との組み合わせは測っていない）。ランダムな文字で、通る最大の 1 列の大きさ（列の数ごと）: 1 列 2,692、2 列 1,344（合計 2,688）、3 列 892（合計 2,676）。
  - **`hash` インデックス**（`CREATE INDEX ... USING hash (col)`）: 4,000,000 文字の `text` と 4,000,000 バイトの `bytea` が入った（上限が実質ない）。`WHERE col = x` に**自動で使われた**（`text`、`bytea` とも `Index Scan`）。`LIKE 'abc%'` には使われなかった（`Seq Scan`）。**`UNIQUE` は作れない**（`access method "hash" does not support unique indexes`）。
  - **主キーの接頭辞**: MySQL は `PRIMARY KEY (body(100))`（`LONGTEXT NOT NULL`）を作れる。PostgreSQL の主キーは式にできない。今の出力は列全体の `PRIMARY KEY` になり、同じ btree の上限があるはずだが、PostgreSQL での失敗は確かめていない（B-252 で確かめた。下）。
  - **SQLite**（B-036 の `--target sqlite`）: **15 表すべてが復元できた**（4,000,000 文字の行、100,000 バイトの BLOB を含む）。大きさの上限は効かない。スキーマは `CREATE INDEX ... (`body`)` の列全体のインデックスで、警告の文言は PostgreSQL と同じ。UNIQUE の弱さ（上の表の「列全体」）は同じ向きで効く。
  - **案の比較**（どれもスキーマをデータで変えない。データを見て、収まる値のときだけ btree にする案は、行を足すだけでスキーマが変わるので採らない）:

    | 案 | 復元 | `WHERE col = x` | UNIQUE |
    | --- | --- | --- | --- |
    | A. 今のまま（列全体の btree） | 値が大きいと止まる（上の表） | 使われる（入る値だけ） | 弱い（MySQL が拒む組を通す） |
    | B. 式インデックス | `n` × 幅 ≤ 2,692 なら通る | 使われない | `UNIQUE INDEX` にできる。MySQL に近い（照合順序の違いは拒めない） |
    | C. 警告して落とす | 通る | 使われない | UNIQUE が消える |
    | D. `hash` | 通る | 使われる | 作れない |
  - 【判断（案）】
    - **非 UNIQUE の接頭辞インデックス: D（`hash`）にする**。復元が止まらず、`WHERE col = x` の用途を残せる。範囲と並べ替えには使えなくなるので、警告に書く。
    - **UNIQUE の接頭辞インデックス: B の `CREATE UNIQUE INDEX ... (left(col, n))` にする**（バイナリ型は `substring`）。MySQL が拒む組の一部を拒み続けられる。`n` × その文字集合の最大バイト幅が 2,692 を超えるとき（`utf8mb4` の 674 文字以上など）は、失敗しうるので、C（警告して落とす）にする。UNIQUE を落としても、MySQL のデータは一意だったので、復元は通る。
    - **主キーの接頭辞**: 式にできない。この項目では扱わない（別件。PostgreSQL での失敗を確かめてから決める）。
    - **SQLite 向け（B-036）は変えない**。復元は通るので、今の警告のままにする（影響しない）。
    - 警告の文言は、どの案でも、ダンプ時に出す文を「何に変わったか」を言う形に直す。出力の形（`CREATE INDEX` の中身）が変わるので、実装のときは README の該当節（PostgreSQL 向けのインデックス）も同じ変更で直す。
  - 別件（この項目では実装しない）: 接頭辞のない列でも、MySQL が通して PostgreSQL が通さないインデックスがある。MySQL の鍵の長さの上限は 3,072 バイトで、PostgreSQL の約 2,692 バイトより大きい。たとえば `VARCHAR(700)`（`utf8mb4` で 2,800 バイト）の列の通常のインデックスは、4 バイト文字が詰まった値で失敗しうる。今回は試していない（B-252 で確かめた。下）。
  - 確認していない: PostgreSQL 14〜16、18、MariaDB / MySQL 5.7 / 5.6 / 8.0 が読み出し元のとき（8.4 で作った DB だけ）。`docker-entrypoint-initdb.d` での復元（`psql` は `ON_ERROR_STOP` なしで流した）。ブロックサイズが 8kB でない PostgreSQL。`default_toast_compression = lz4` のときの圧縮が効く値の限界。`text` 以外の文字列型（`varchar`、`char`）と、`utf8mb4` 以外の文字集合（`cp932` など）での `left()` の文字数と MySQL の接頭辞の長さの一致。`hash` インデックスの大きさ・作成と更新の時間、`WHERE col = x` 以外（`IN`、結合）での使われ方。式の `UNIQUE INDEX` が外部キーの参照先にならないこと（MySQL も接頭辞は参照できない）。
  - 対応（B-251。確認日: 2026-12-23）: 上の案を `internal/writer/postgresindex.go` に実装した。対象は、主キー以外の、接頭辞を持つインデックス。主キーと SQLite 向けは変えていない。
    - 単一列の非 UNIQUE は `USING hash`（`DESC` は付けない。列全体が収まる場合は、下の B-287 で上書き）。単一列の UNIQUE と、複数列のインデックス（UNIQUE か否かを問わない）は式の btree（`left` / `substring`。`DESC` は残す）。収まると言えないものは、警告して出さない（名前も取らない）。
    - 収まるかは、索引行の最大の大きさで決める: ヘッダ 8 バイト（どれかの列が `NULL` なら 16）+ 列ごとの「値の最大 + 長さのヘッダ 4 を 4 の倍数に切り上げた大きさ」（固定長の型は整列の余白込みの大きさ）≤ 2,704。単一列では値の最大 2,692 と同じ。**複数列では「最大バイト数の合計が 2,692 以下」より少し厳しい**（text 2 列は合計 2,688、NULL になりうる `int` と text は text が 2,684 まで）。`postgres:17`（17.12）で、text 2 列の通る最大の合計が 2,688、3 列が 2,678、`NULL` の `int` と text の組の text が 2,684 だった。
    - 文字の最大バイト幅は、MySQL の文字集合の幅ではなく **UTF-8 にしたときの幅**（`ascii` は 1、`utf8mb4` / `utf16` / `utf32` / `gb18030` と知らない文字集合は 4、ほかは 3）。PostgreSQL は UTF-8 で持つので、`latin1` でも 1 文字が 3 バイトになりうる。`--latin1-as-utf8` の列はバイト列を UTF-8 として読むので、4 として数える。`enum` は最長のメンバーの文字数 × 幅（`set` は型の定義全体の長さ）。
    - **CockroachDB v26.4.0 は `USING hash` を拒否する**（`unimplemented: this syntax`）。式のインデックス（`left`、`substring`、`DESC`）は通る。README の互換性の表の CockroachDB は `Conditional` にした。
    - 統合テスト（`TestPostgresPrefixHashIndex`、`TestPostgresPrefixExpressionIndexes`）で、圧縮の効かない 10,000 文字の値が復元できること、上の境界の大きさの行が式のインデックスのまま入ることを確かめる。
  - 対応（B-287。確認日: 2026-12-24）: 非 UNIQUE の接頭辞インデックスは、単一列でも複数列でも、**列全体の値が必ず btree に収まるなら、列全体の btree** にする（`DESC` は残す。範囲検索と `ORDER BY` に使え、CockroachDB にも復元できる）。収まるかは、上と同じ計算を接頭辞なしの列で行う（`NULL` のときのヘッダーを含む）。`TEXT` / `TINYTEXT` / `BLOB` / `TINYBLOB` は上限なしと扱う。収まると言えないときは B-251 のまま（単一列は `hash`、複数列は式の btree か警告）。UNIQUE は変えない。B-251 の「単一列の非 UNIQUE は `hash`」はこの条件で上書きする。
    - 統合テスト（`TestPostgresPrefixWholeColumnRestore`）で、`utf8mb4` の `VARCHAR(673)` に 4 バイト文字 673 個（圧縮が効かない値）を入れた行が、PostgreSQL と CockroachDB v26.4.0 の列全体の btree に復元できることを確かめる。
  - 対応（B-296。確認日: 2026-12-24）: `--target cockroachdb` を `postgres` の writer の派生として足した。`--target postgres` の出力は変えていない。
    - 2026-12-24 の実測: CockroachDB v26.4.0（単一ノード）では、圧縮の効かない 3,000 / 16,000 / 100,000 / 1,000,000 / 4,000,000 バイトの値が、普通のインデックス、UNIQUE、主キーのどれにも入った。4 MB を超える大きさと複数ノードは未確認。そのため非 UNIQUE の接頭辞インデックスは、単一列でも複数列でも、列全体の普通のインデックス（`DESC` は残す）にし、`hash` も式も使わない。UNIQUE と主キーは `postgres` と同じ出し方（UNIQUE の接頭辞は式のまま）にした。
    - CockroachDB v26.4.0 は、`NULL IN (flag, 1)` のほか、左辺が `NULL` でない型の混ざるリスト（`a IN (flag, 1)`、`TRUE IN (flag, 1)`、`a IN (name, 1)` など）も拒否し、型の合わない `name IN (1, 2)` も拒否することを実測した（`a IN ('1', '2')` と `NULL IN (flag, TRUE)` は通る）。`--target cockroachdb` では、IN リストの要素の型が混ざる形と、左辺とリストの型が合わない形を警告して出力しない。`--target postgres` では従来どおり（`NULL IN (flag, 1)` は出力する）。`check --target cockroachdb` は `postgres` と同じ値の検査（C09 / C11 / C17）を行う。`--pg-schema` も `cockroachdb` で使える。
    - 追加の実測（確認日: 2026-12-25。CockroachDB v26.4.0 の `CREATE VIEW`）と、それに合わせた判定。前の項の「型の混ざる形」だけでは、拒否される形が出力されていた。
      - 系統（boolean、数、文字列、JSON、バイナリ、日付時刻、interval、bit）が違うオペランドは拒否される（`s IN (json列)`、`s IN (1)`、`d IN (1)`、`bit列 IN (0, 1)`、`d IN (interval列)`）。
      - 数は整数 < decimal < 浮動小数、日付時刻は date < timestamp < timestamptz の順がある。長さ 3 までの全リスト（数 930 通り、日付時刻 156 通り）で、次の規則が実測と一致した。列は左から順に型を決め、前の列より下の列があると拒否される（`NULL IN (decimal列, int列)`、`NULL IN (int列, double列, decimal列)`）。左辺の列は先頭の列より上だと拒否される（`decimal列 IN (int列)`）。左辺のリテラルは、リストの最も上の列より上だと拒否される（`2.5 IN (int列)` は拒否、`2.5 IN (int列, decimal列)` は通る）。
      - 小数のリテラルは、列が整数だけのリスト（`int列 IN (1, 2.5)`）と、整数の列を左辺にしたリテラルだけのリストで拒否される。`int列 IN (int列, decimal列, 2.5)`、`2.0`、`1e3`、`NULL IN (1, 2.5)` は通る。
      - `BIT` のリテラルは `SHOW CREATE VIEW` が `0x01` の形で書き、変換器が元から拒否するので、追加の判定はない。
      - 文字列リテラルは相手の型として解釈される（`d IN ('2020-01-01', d)` は通る）。解釈できない値（`NULL IN (flag, 'x')`）と式（`NULL IN (flag, a + 1)`）は拒否されるが、型を推論しないので、boolean と並ぶ形だけを警告つきで出力する。式が先頭の列より前にあるリストは、列の順を判定しない。
      - ビューを通して読む列は、すべての枝の型が同じなら型を引き継ぐ。
      - `CHECK` 制約の IN リストも拒否されるが（`CHECK (a IN (flag, 2))`）、判定せず、`README.md` に書いた。
    - `task test:integration:cockroach` は `MYSQLDANCE_TEST_PG_TARGET=cockroachdb` で `--target cockroachdb` の出力を復元する。`TestPostgresPrefixCockroachDB` で 2,704 バイトを超える圧縮の効かない値を持つ接頭辞インデックスの表を復元し、`TestPostgresViewMixed` で `NULL IN (flag, 1)` と `TRUE IN (flag, 1)` などが出力されないことを確かめる。
- 【確認済み・案あり】PostgreSQL 向けの、接頭辞のない列のインデックスと接頭辞つきの主キー（B-252。確認日: 2026-12-24。コードは変えていない）。**どちらも、圧縮の効かない大きい値で復元が止まる**。
  - 確かめ方: Docker の `mysql:8.4`（8.4.13）と `postgres:17`（17.12、aarch64）。MySQL の DB `b252` に表ごとに 1〜2 行を入れ、このブランチをビルドした `mysqldance --target postgres` で出力した。空の DB に、`psql`（`ON_ERROR_STOP` なし）でファイルをバイト順に 1 つずつ流し、表ごとの行数を見た。同じ出力を `postgres:17` の `/docker-entrypoint-initdb.d` にも置いて起動した。値は乱数で、文字列は CJK 拡張 B（U+20000〜U+2A6DF。UTF-8 で 4 バイト）または英数字、バイナリは任意のバイト。測定のスクリプトはリポジトリに入れない。再現に要る形は次のとおり（値はクライアント側で作り、リテラルで入れる）。

    ```sql
    -- 単一列: VARCHAR(n) の n 文字、VARBINARY(3000) の n バイト
    CREATE TABLE t (id INT PRIMARY KEY, v VARCHAR(700), KEY k (v));
    -- 複数列
    CREATE TABLE m (id INT PRIMARY KEY, a VARCHAR(384), b VARCHAR(384), KEY k (a, b));
    -- 外部キーに参照される UNIQUE
    CREATE TABLE up (id INT PRIMARY KEY, code VARCHAR(700) NOT NULL, UNIQUE KEY uq (code));
    CREATE TABLE uc (id INT PRIMARY KEY, code VARCHAR(700), CONSTRAINT fk_uc FOREIGN KEY (code) REFERENCES up (code));
    -- 主キー
    CREATE TABLE pp (body LONGTEXT NOT NULL, PRIMARY KEY (body(100)));
    CREATE TABLE pk (v VARCHAR(700) NOT NULL PRIMARY KEY);
    ```

  - **復元の結果**（エラーは `index row size N exceeds btree version 4 maximum 2704 for index "..."`。表の「N」はその値。失敗したのはすべてデータファイルの `INSERT` で、失敗した表は 0 行）:

    | 対象 | 値 | 復元 | N |
    | --- | --- | --- | --- |
    | `VARCHAR(700)` のインデックス | 4 バイト文字 700 個 | 失敗 | 2816 |
    | `VARCHAR(768)` のインデックス | 4 バイト文字 768 個 | 失敗 | 3088 |
    | `VARCHAR(700)` のインデックス | 4 バイト文字 673 個 / 674 個 | 成功 / 失敗 | - / 2712 |
    | `VARCHAR(768)` のインデックス | 英数字 768 文字 | 成功 | - |
    | `VARBINARY(3000)` のインデックス | 3000 バイト | 失敗 | 3016 |
    | `VARBINARY(3000)` のインデックス | 2692 / 2693 バイト | 成功 / 失敗 | - / 2712 |
    | `(VARCHAR(384), VARCHAR(384))` のインデックス | 4 バイト文字が各 384 個 | 失敗 | 3088 |
    | 同上 | 各 336 個 / 337 個と 336 個 | 成功 / 失敗 | - / 2712 |
    | 外部キーに参照される `UNIQUE`（`VARCHAR(700)`。親と子に同じ値） | 4 バイト文字 700 個 | 親も子も失敗 | 2816 |
    | 接頭辞つきの主キー `(body(100))`（`LONGTEXT`） | 英数字 2692 / 2693 文字 | 成功 / 失敗 | - / 2712 |
    | 接頭辞のない主キー `VARCHAR(700)` | 4 バイト文字 700 個 | 失敗 | 2816 |

    - 子の表の失敗は、外部キーの列のインデックス（MySQL が作るもの。出力では `uc__fk_uc`）で起きる。親も子も 0 行なので、後の `ADD CONSTRAINT ... FOREIGN KEY` は成功し、外部キーだけが残る。
    - 親に、大きい値の行（参照されない）と短い値の行（子が参照する）を 1 つの `INSERT` で入れると、親は 2 行とも入らず、子の行は入る。そのため `90-constraints.sql` の `ADD CONSTRAINT` が `violates foreign key constraint`（`Key (code)=(short) is not present`）で失敗し、外部キーがなくなる。
    - 接頭辞つきの主キーのダンプ時の警告は `index PRIMARY covers a column prefix; the whole column is indexed` で、復元が止まりうることを言っていない。接頭辞のないインデックスと主キーには、警告がない。
    - `docker-entrypoint-initdb.d` では、最初の失敗（バイト順で最初の `b2693`）で `psql` が止まり、コンテナは終了コード 3 で終わった。以降のファイルは流れない。
  - **ほかの形を `postgres:17` で試した結果**:
    - `hash` は `UNIQUE` にも複数列にもできない（`does not support unique indexes` / `multicolumn indexes`）。
    - 単一列の `EXCLUDE USING hash (v WITH =)` は、12,800 バイトの値が入り、重複を拒否し、`WHERE v = 'a'` に使える（`enable_seqscan = off` で確認）。`ON CONFLICT DO NOTHING` は使えるが、`ON CONFLICT (v)` は使えない。外部キーの参照先にはできない。
    - `md5(v)` の式の `UNIQUE INDEX` も、大きい値が入り、重複を拒否する。
    - 外部キーの参照先は、列そのものの UNIQUE か主キーが要る。式の `UNIQUE INDEX`（`left(v, 600)`、`md5(v)`）、`hash` インデックス、`EXCLUDE` は参照できない（`there is no unique constraint matching given keys`）。
    - データを入れた後に `CREATE INDEX` / `ADD PRIMARY KEY` をすると、失敗しても行は残る（インデックスと、それを参照する外部キーだけがなくなる）。
  - **案の比較**（どれも、B-251 と同じくスキーマをデータで変えない。宣言の最大の大きさで決める）:

    | 対象 | 案 | 復元 | 失うもの |
    | --- | --- | --- | --- |
    | 非 UNIQUE の単一列 | 今のまま | 値が大きいと止まる | 行（`INSERT` の単位）か、初期化全体 |
    | 同上 | 収まると言えないものは `hash` | 通る | 範囲検索と並べ替え。CockroachDB は `hash` を拒否する |
    | 同上 | 警告して落とす | 通る | 等値の検索もできない |
    | 非 UNIQUE の複数列 | 今のまま | 値が大きいと止まる | 同上 |
    | 同上 | 収まる先頭側の列だけの btree（先頭の列だけでも収まらなければ `hash`） | 通る | 後ろの列での絞り込みと並べ替え |
    | 同上 | 警告して落とす（B-251 の接頭辞の複数列と同じ） | 通る | インデックス全体 |
    | UNIQUE と主キー | 今のまま + 警告 | 値が大きいと止まる（黙っては落ちない） | なし（収まるデータでは今と同じ） |
    | 同上 | 落とす / `md5` の式 / `EXCLUDE` | 通る（外部キーを除く） | 外部キーの参照先。`EXCLUDE` と式は、主キーの代わりにならない |
    | 全部 | インデックスをデータの後に作る | 行は入る。`ON_ERROR_STOP` では止まる | 出力の形が全部変わる。`initdb.d` は直らない |

  - 【判断（推奨）】対象は、接頭辞のないインデックスと主キーだけ。接頭辞を持つ主キー以外のインデックスは、B-251 / B-287 のまま。
    - **非 UNIQUE の単一列**: 宣言の最大が収まると言えないものは `hash` にする（B-251 の接頭辞インデックスと同じ扱い）。
    - **非 UNIQUE の複数列**: 収まる先頭側の列だけの btree にする。先頭の列の等値と範囲の検索が残る。
    - **接頭辞のない UNIQUE と、主キー（接頭辞つきを含む）**: 出力は変えず、復元が止まりうることをダンプ時に警告する。落とすと制約と外部キーの参照先がなくなり、置き換える形はどれも外部キーから参照できない。失敗は復元のエラーとして出る。
    - データの後に作る案は採らない（`initdb.d` が直らない）。
    - 代償: 宣言の最大で決めるので、今のデータでは復元できるインデックスも変わる。`utf8mb4` では `VARCHAR(674)` 以上の単一列と、`VARCHAR(255)` 3 列のような複合が当たる（3 列は索引行の最大が 3,080 バイト。B-251 の式からの計算で、試していない）。
  - 実装は B-291（完了。下）。
  - 確認していない: PostgreSQL 14〜16 と 18、CockroachDB、MySQL 8.4 以外の読み出し元、`latin1` / `cp932` の列、ブロックサイズが 8kB でない PostgreSQL、3 列以上の複合、`initdb.d` が失敗した後のコンテナの再起動。
  - 対応（B-291。確認日: 2026-12-25）: 上の推奨を `internal/writer/postgresindex.go` と `internal/writer/postgres.go` に実装した。対象は接頭辞のないインデックスと、主キー（接頭辞つきを含む）。判定は B-251 / B-287 と同じ `pgBtreeKeys`（宣言の最大の大きさ。データは見ない）で行う。
    - 接頭辞のない非 UNIQUE のインデックス: 収まると言えないものは形を変える。単一列は `USING hash`（列全体。`DESC` は付けない）。複数列は、収まる先頭側の列だけの btree（`DESC` は残す）。先頭の列だけでも収まらなければ、先頭の列の `USING hash`。警告は形が変わったことと何になったかを言う。収まるものは今のまま、警告も出さない。
    - 接頭辞のない UNIQUE と、主キー（接頭辞つきを含む）: 出力は変えず、収まると言えないときは「大きな値で復元が止まりうる」と警告する（`index ... is not certain to fit a PostgreSQL btree row; a large value can stop the restore`）。接頭辞つきの主キーは従来の接頭辞の警告も出す。
    - `--target postgres` のときだけ。`--target cockroachdb` の出力は B-296 のまま（接頭辞のないインデックスも列全体のままで、`hash` も警告も出さない）。SQLite と MySQL 向けは変えない。
    - 単体テスト（`TestPostgresWholeIndex`、`TestPostgresWholeUniqueIndexWarns`、`TestPostgresWholePrimaryKeyWarns`、`TestCockroachDBWholeIndexUnchanged`）を足し、境界（`utf8mb4` の `VARCHAR(673)` は収まり、`VARCHAR(700)` は収まらない）を確かめた。統合テスト（`TestPostgresWholeColumnHashForeignKey`）で、外部キーの子の列のインデックスが `hash` になっても `ADD CONSTRAINT` で外部キーが作られることを確かめる。
- 【確認済み】MariaDB と MySQL 5.7 は、DB 名つきで作ったルーチンとイベントの見出しに、DB 名の修飾を**返さない**（B-255。確認日: 2026-12-23。`mariadb:10.11`（10.11.19）、`mariadb:11.4`（11.4.13）、`mysql:5.7.44`。コードは変えていない）。
  - 方法: `sql_mode=''`（ダンプのセッションと同じ）で、別の DB `other` を `USE` した状態から、`CREATE PROCEDURE qexp.p() ...`、`` `qexp`.`pq` ``、`qexp . pd`（点の前後に空白）、`CREATE FUNCTION qexp.f() ...`、`` `qexp` . `fq` ``、`CREATE EVENT qexp.e ... DISABLE`、`` `qexp`.`eq` `` を作り、`mysql` / `mariadb` クライアントで `SHOW CREATE` を読んだ。`p`、`f`、`e` は、`USE qexp` のあとでも読んだ。本体には DB 名を書かない。
  - 結果: 3 つのサーバーとも、見出しはどの書き方でも `` CREATE DEFINER=`root`@`%` PROCEDURE `p`() ``、`` FUNCTION `f`() ``、`` EVENT `e` ON SCHEDULE ... `` で、修飾が無い。同じ接続で作ったトリガー（`CREATE TRIGGER qexp.trg BEFORE INSERT ON qexp.t ...`）は、3 つとも書かれたとおり `qexp.` つきで返った（B-152 で取り除いている分）。
  - このため、ルーチンとイベントの見出しを書き換える処理は足さない。
  - 確認していないこと: MySQL 5.6 / 5.5 / 8.x / 9.x、上の版以外の MariaDB と 5.7、`IF NOT EXISTS` / `OR REPLACE` つきで作ったもの、`ANSI_QUOTES` などの `sql_mode` で作ったもの、`ALTER EVENT ... RENAME TO` で DB 名を付けたもの、MariaDB のパッケージ（ダンプは対象外としてエラーにする）。本体の中の DB 名は別の話で、B-154 の警告の対象。
- 対象バージョンは MySQL 8.0 系以降で決定済み（10.5 節）。MariaDB は B-037 で差異を確認済み（上）、B-038 で対応した（`dialect` に、セッション設定・ビュー依存の取得・既定値の読み方を持たせた。ビュー依存は `VIEW_DEFINITION` の `` `schema`.`name` `` を大文字小文字を区別せずに探す）。5.7 系は B-039 で差異を確認した（上）。対応は B-040。5.6 は B-079 で差異を確認した（上）。B-095 で対応した（`dialectFor` が 5.6 を `mysql57` にする。`dialect` の中身は変えていない。専用の統合テストは `task test:integration:mysql56`）。

## 12. バックログ（MVP の範囲外。後で課題として積む）

- **MyISAM など非トランザクションテーブルの一貫性**: MVP は警告して続行する。将来は `LOCK TABLES ... READ` や `FLUSH TABLES WITH READ LOCK` による取得を検討する。古いデータを持ってくる話と合わせて扱う。
- **MariaDB 対応**: 「バージョン差」ではなく「DBMS の方言差」として扱う。バージョン依存の処理を1か所にまとめる方針（10.5 節）を、方言差にも広げる。主な差異: `SHOW CREATE TABLE` の既定値の書式（`current_timestamp()`）、照合順序（`utf8mb4_uca1400_ai_ci` 等）、JSON が `LONGTEXT` + `CHECK`、シーケンス・システムバージョニングテーブル・`UUID`/`INET6` 型、`VIEW_TABLE_USAGE` がない（ビュー依存解決の代替が必要）、認証プラグイン、`sql_mode`。このうち `sql_mode` 以外の差異は B-037 で実機確認済み（11 節）。認証は `root` のパスワード認証が通ることだけ確認した。`COLUMN_DEFAULT` の読み方など、記憶になかった差異も見つかった。
- **MySQL 5.7 系など古いバージョンの対応**: 5.7 の差異は B-039 で実機確認済み（11 節）。実装は B-040。5.6 以前は対象外。
- **並列取得**（スナップショットを複数接続で揃える方法を含む）。【実装】B-042（`--jobs`。6.1 節）。出力が並列度によらないことのテストは B-043。
- **PostgreSQL / SQLite 向け出力**（boolean 変換、外部キーを後付けする順序など）。
  - 【実装】SQLite は B-036 で対応した（`--target sqlite`）。ライタは `internal/writer` の `SQLite`。テーブル定義は `SHOW CREATE TABLE` を解析せず、`information_schema` から構造（`source.TableDef`）で読んで組み立てる。構造が要るライタだけが `Writer.NeedsDefs()` で `true` を返し、`dump` がその時だけ `Snapshot.Defs` を呼ぶ。MySQL の出力は変わらない。写せないもの（ビュー、生成列、`ON UPDATE`、式の既定値、FULLTEXT / SPATIAL / 式のインデックス、CHECK、他 DB への外部キー）は警告して出力しない。値の正確さを優先し、`DECIMAL` / `BIGINT UNSIGNED` / `BIT(64)` は `TEXT` にして文字列で書く（SQLite が桁あふれを `REAL` にして値を変えるため）。1 レコード 1 行を保つため、文字列中の改行は `'a'||char(10)||'b'` と書く。PostgreSQL は B-035 で、同じ `--target` に値を足す。
  - 【実装】SQLite のビューは B-062 で、許可リスト方式で変換する（`internal/writer/sqliteview.go`）。`SHOW CREATE VIEW` の本文をトークン分割し、既知の語（`SELECT` の句、`JOIN`、`CASE`、`COUNT` / `COALESCE` などの関数）だけを通す。`ALGORITHM` / `DEFINER` / `SQL SECURITY` と文字コード指定子は除き、`IF` は `CASE WHEN`、`CONCAT` は `||` に書き換える。それ以外（未知の関数、`WITH CHECK OPTION`、`<=>`、ウィンドウ関数、別 DB の参照）と、出力しなかったビューを読むビューは、理由つきの警告にして出力しない。意味が変わりうる式（文字列リテラル、`LIKE`、`GROUP BY`、`ORDER BY`、`/` など）を含むビューは出力したうえで、ビューごとに注意の警告を出す。SQLite は `CREATE VIEW` の時点で参照先を調べないため、出力しなかった生成列を読むビューは、リストアは通り、問い合わせた時に失敗する（検出しない）。MySQL 8.0 / 8.4 の実機の `SHOW CREATE VIEW` を、実機の SQLite（`modernc.org/sqlite`）にリストアして、行が一致することを確かめた。
  - 【実装】PostgreSQL のビューは B-064 で、同じ許可リストの変換器を方言（`viewDialect`）で切り替えて使う（`internal/writer/sqliteview.go` と `postgresview.go`）。識別子は `"` で囲み直し、`IFNULL` は `COALESCE`、`CONCAT` は各引数を `CAST(... AS text)` した `||`、`LIMIT n,m` は `LIMIT m OFFSET n` に書き換える。`ROUND` は `double precision` に 2 引数の形がないので許可しない。【決定】PostgreSQL は `CREATE VIEW` の時点で型と `GROUP BY` を検査し、通らないビューはリストア全体（`ON_ERROR_STOP`）を止めるため、確実に通らない形を静的に検出して出力しない: boolean 列（`TINYINT(1)`。列名だけで判定し、別名・別テーブルの同名列は解決しない＝過剰に拒否する側に倒す）を数として使う式（数との比較、算術、`SUM` などの引数）、主キーが全て `GROUP BY` に入っていない非集約列の `SELECT`（`UNION` は枝ごと、サブクエリは見ない）。MySQL は `WHERE flag` を `flag <> 0` と出力するため、これも拒否される。式の型が分からないと見つけられないもの（数に `UPPER()` など）は検出せず、統合テストにも出ていない（検査を広げる方針と、14〜18 の実機の結果は 21 節、B-115）。DO ブロックで包んで失敗を警告にする案は、出力が読みにくく、ダンプ時に警告が出せないため採らなかった。ビューの名前は、テーブル・インデックスと同じ名前空間なので、衝突したら出力しない。MySQL 8.4 の実機の `SHOW CREATE VIEW` を PostgreSQL 14 / 17 / 18 にリストアして、行が一致することを確かめた（`TestPostgresViews`）。
- **巨大テーブルの主キー範囲による分割出力**（ファイル名末尾に番号を足す）。
- **大規模データ向けのストリーム処理**。【実装】キーのあるテーブルは B-044 で対応した。`source.EachRow` が行を 1 行ずつ渡し、`Writer.NewRowWriter` が行を受けて、ファイルが要るたびに dump の `open` を呼ぶ（`datafile.Stream` が INSERT とファイルの区切りを行の内容だけで決める）。`--rows-per-file` のときの部品の名前は総数に依存するので、一時ファイルに書き、テーブルの終わりでリネーム先を決める。出力はバイト単位で変わらない。
  - 【実装】キーなしテーブルは B-045 で外部ソートにした（`internal/extsort`）。キーは各セルの MySQL リテラルをカンマでつないだ文字列（従来と同じ。バイト順）、値は行を直列化したもの。メモリ上限（`--sort-memory`、既定 64MiB）まで集めて並べ替え、超えたら並べ替え済みの塊を一時ファイルに書き、最後に k 路マージで返す（塊が 64 を超えるときは 64 本ずつ多段にマージする）。一時ファイルは出力ディレクトリ内の `.mysqldance-sort-NNNN.tmp`（`--file-mode` と同じモード）で、マージし終えた塊からすぐ消し、失敗・中断時は `stage.discard`、KILL で残ったものは次の実行の `sweepTemps` が消す。【判断】一時ファイルを出力ディレクトリに置くのは、出力と同じファイルシステムで、掃き出しの仕組みを共有できるため。【判断】全行を読み終えてから 1 行目を書くので、キーなしテーブルは先頭の出力が遅い（ストリームではない）。100 万行（1 行約 200 バイト）の実機測定は、上限 16MiB でライブヒープのピークが約 26MB（行を保持すると数百 MB）。
- **トリガー、ストアドルーチン、イベントのダンプ**。【実装】トリガーは B-046、ストアドルーチンは B-047 で対応した（イベントは B-048）。
  - ファイル名は `<db>.20-triggers.sql`。辞書順でデータの後・制約ファイル（`90`）の前になるので、トリガーはロードの後に作られ、ロード中に動かない。トリガーのない DB はこのファイルを作らず、前回のファイルは古いファイルとして消える。
  - 【判断】`DEFINER=...` はビューと同じ理由で除く。作成時の `sql_mode` はトリガーごとに `SET SQL_MODE` で残す（本体の解釈が変わるため）。接続の文字コードは残さない（固定ヘッダーの `utf8mb4`）。
  - 【判断】本体に `;` があるので、`DELIMITER`（`$$`。文に含まれる、または文の末尾の文字と結びつくなら、次の `//`、`##`、`%%`、`!!`、`$$$`、…）で区切る。`DELIMITER` で始まる行がある本体はエラーにする（クライアントがコマンドとして実行するため。B-103 の実機の確認では、既定のクライアントは実行せず、危ないのは引用符とコメントの外の桁 0 の行だけだった。11 節）。`DELIMITER` は `mysql` クライアントのコマンドで、`docker-entrypoint-initdb.d` はクライアントで流すので通る。
  - 順序: テーブル → タイミング → イベント → 実行順（`ACTION_ORDER`）→ 名前。同じテーブル・タイミング・イベントのトリガーは実行順に作るので、復元後も同じ順に動く。
  - MySQL 以外のターゲット（SQLite、PostgreSQL）は本体が MySQL の構文なので出力せず、トリガーごとに警告する。
  - ストアドルーチン（B-047）: ファイル名は `<db>.15-routines.sql`（データの後、トリガーの前。トリガーがルーチンを呼べるため）。`SHOW CREATE PROCEDURE` / `SHOW CREATE FUNCTION` の文を、トリガーと同じ形（`DROP ... IF EXISTS`、`SET SQL_MODE`、`CREATE`）で `DELIMITER` 区切りに出す。区切りの選び方、`DEFINER` の除去、`DELIMITER` で始まる行のエラー、文字コードを残さないことはトリガーと同じ（部品は `schemafile` で共有）。【判断】`DEFINER` を除くので、`SQL SECURITY DEFINER`（既定）のルーチンは復元したユーザーの権限で動く。ルーチン同士は作成時に依存しない（本体が呼ぶものをサーバーは調べない）ので、順序はプロシージャ → ファンクション、各々名前のバイト順（実行ごとに同じにするためだけ）。`PROCEDURE` と `FUNCTION` 以外（MariaDB のパッケージ）はエラー。MySQL 以外のターゲットは警告して出力しない。実機の確認は MySQL 8.0 / 8.4 の統合テスト（復元して `information_schema.ROUTINES` と `PARAMETERS` の定義が一致し、本体の `;` が通り、復元後に呼べること）。5.7 / 5.6 / MariaDB は未確認。
  - イベント（B-048）: ファイル名は `<db>.25-events.sql`（データ・ルーチン・トリガーの後、制約ファイルの前。本体がルーチンを呼びトリガーを動かせるため）。`SHOW CREATE EVENT` の文を、トリガー・ルーチンと同じ形（`DROP EVENT IF EXISTS`、`SET SQL_MODE`、`CREATE`）で `DELIMITER` 区切りに出す。`DEFINER` の除去、区切りの選び方、`DELIMITER` の行のエラーは同じ。イベントはさらに作成時の `time_zone`（`SHOW CREATE EVENT` の列）を `SET TIME_ZONE` で付ける（スケジュールの `AT` / `STARTS` / `ENDS` と本体の実行はそのゾーンで読まれ、ヘッダーの `+00:00` では変わってしまう。ゾーンが空ならエラー）。【決定】復元と同時に実行される問題は、状態（`ENABLE` / `DISABLE` / `DISABLE ON SLAVE`）を元のまま出力し、README に明記する。定義が元と完全に一致する（mysqldump と同じ挙動）ことを優先し、止めたい人は復元先で `event_scheduler=OFF` にする。常に `DISABLE` で出す案と、切り替えフラグの案は取らなかった（前者は定義が一致しない、後者は範囲が広がる）。順序は名前のバイト順。MySQL 以外のターゲットは警告して出力しない。実機の確認は MySQL 8.0 / 8.4 の統合テスト（復元して `information_schema.EVENTS` の定義が一致し、状態が保たれること）。5.7 / 5.6 / MariaDB は未確認。
- **出力のアトミック化**: 一時的な名前で書いてからリネームし、ダンプが途中で失敗しても出力先に不完全な DB が残らないようにする（MVP は失敗時に不完全になりうることを README に明記している）。
- **差し替え可能なライタ**: 8 節は一部しか実現していない。型付きのレコード値は入った（B-033）が、ライタは MySQL 向けの `datafile` / `schemafile` だけ。他 DBMS 出力の前に、ライタのインターフェースを入れる（B-034）。
- **読み出し元の検査機能**: 13 節に案を書いた（B-078。コードは変えていない）。実装は、案を見てから別項目にする。
- **`latin1` の列に入った UTF-8**: 14 節に案を書いた（B-081。コードは変えていない）。実装は、案を見てから別項目にする。
- **ダンプの差分の要約**: 15 節に案を書いた（B-083。コードは変えていない）。実装は、案を見てから別項目にする。
- **PostgreSQL 向けの接頭辞インデックス**: 11 節に実機の結果と案を書き（B-142）、B-251 で実装し、B-287 で列全体が収まる非 UNIQUE を列全体の btree にした（11 節）。主キーの接頭辞と接頭辞のないインデックスは、復元が止まることを B-252 で確かめた（11 節）。B-291 で、接頭辞のない非 UNIQUE は形を変え、UNIQUE と主キーは警告するようにした（11 節）。

## 13. 読み出し元の検査機能の設計案（B-078）

この節は**案**であり、コードは変えていない。接続先のサーバーを前もって調べ、「このオプションで読める」「この設定は要注意」を、ダンプを始める前に報告する機能（`mysqldance check`）の形を決める。

### 13.1 位置づけ

- 検査するのは**読み出し元だけ**。本ツールが接続できるのは読み出し元だけで、復元先には接続しない（13.8）。
- ダンプが今エラーや警告にしていることを、**ダンプの前に、まとめて**示すのが主な価値である。ダンプは最初の 1 つで止まる（例: 権限のないビューが 3 つあっても 1 つ目で止まる）が、検査は全部を列挙する。
- ダンプの動作は変えない。`check` は別のサブコマンドで、既存のコマンドライン（`mysqldance [flags] -o DIR DB...`）は変わらない。

### 13.2 実機で確かめたこと

確認日: 2026-11-12。`mysql:8.4`（8.4.13）、`mysql:5.7.44`、`mysql:5.6`（5.6.51）、`mariadb:10.11`（10.11.19）。5.6 と 5.7.44 は `--platform linux/amd64`（エミュレーション）。検査の問い合わせを `mysql` クライアントで流して確かめた。コードは変えていない。

- **権限の読み方**:
  - 8.4 で、ロール経由で `SELECT, RELOAD, SHOW VIEW` を持つユーザー（`SET DEFAULT ROLE` 済み）に対して、`SHOW GRANTS FOR CURRENT_USER()` は有効なロールの権限をまとめた行（`GRANT SELECT, RELOAD, SHOW VIEW ON *.* TO ...`）を返した。`information_schema.USER_PRIVILEGES` は、同じユーザーの行が `USAGE` だけで、**ロール経由の権限を含まない**。つまり `USER_PRIVILEGES` で `RELOAD` の有無を調べると、ロールで権限を持つアカウントを誤って「なし」と判定する。権限は `SHOW GRANTS FOR CURRENT_USER()` で読む。
  - `USER_PRIVILEGES` は、8.4 では**他のユーザーの行も返す**（`GRANTEE` で自分に絞る必要がある）。
  - `SHOW GRANTS` の書式は版で違う: 5.6 と 5.7.44 は `GRANT ALL PRIVILEGES ON *.* TO 'root'@'%' ...`（単引用符）、8.4 と MariaDB は `` `root`@`%` ``（逆引用符）。5.6 と MariaDB の `IDENTIFIED BY PASSWORD '*...'`（ハッシュ）が行に入る。MariaDB は `GRANT PROXY ...` の行も返す。**行の全文をログに出してはならない**（ハッシュが入る）。権限名だけを取り出す。
  - 列単位の権限は、`information_schema.COLUMN_PRIVILEGES`（8.4）と `SHOW GRANTS` の `GRANT SELECT (`id`) ON `probe`.`inno` ...` に出る。このとき `SHOW CREATE TABLE` は全列を出す一方で、`information_schema.COLUMNS` は権限のある列だけ（既存の `checkAllColumnsVisible` が使う差）。
- **`FLUSH TABLES WITH READ LOCK`（FTWRL）の権限**: 8.4 で、`RELOAD` を持たず `FLUSH_TABLES`（動的権限）だけを持つユーザーで FTWRL が**通った**。`BACKUP_ADMIN` だけでは通らず、`Error 1227: Access denied; you need (at least one of) the RELOAD or FLUSH_TABLES privilege(s) for this operation` になった。現在のエラー文言（`connect.go` の「requires the RELOAD privilege」）と README の「Required privilege: RELOAD」は `FLUSH_TABLES` を言っていない（8.0 は未確認）。**B-104 で確かめて直した**: 8.0 と 8.4 の両方で、`SELECT` と `FLUSH_TABLES` だけのアカウントが、MyISAM の表のあるダンプを `--jobs 1` と `--jobs 2` で実行でき（ロックは `Close` まで効く）、`TestFlushTablesPrivilegeIsEnough` で確かめている。5.7.44 と MariaDB（10.11 / 11.4）は `GRANT FLUSH_TABLES ON *.* ...` が構文エラー（1064）で、`FLUSH_TABLES` という権限が無い。5.6 は 5.7 と同じ文法のため未確認（5.6 の実機では試していない）。エラー文言（`lockPrivilegeNote`）、`--jobs` のヘルプ、README は「`RELOAD`（8.0 以降は `FLUSH_TABLES` でも可）」と書く。FTWRL は他のセッションの書き込みを止めるので、**権限を調べるためにロックを取ってはならない**。権限は `SHOW GRANTS` から読む。
- **`SHOW VIEW`**: 8.4 で、`SELECT` だけを持つユーザーは `information_schema.VIEWS.VIEW_DEFINITION` が空（長さ 0。`NULL` ではない）で、`SHOW CREATE VIEW` は `Error 1142: SHOW VIEW command denied` になる。既存の `viewDefinitions`（5.7 と MariaDB）は空の定義をエラーにする。8.x の `viewTableUsage` は定義を読まないので、**`SHOW CREATE VIEW` の段で初めて失敗する**。検査は全ビューに `SHOW CREATE VIEW` を実行して、失敗したビューを列挙する。
- **サーバーの変数**（`@@GLOBAL.`。読めない変数は `Error 1193: Unknown system variable` になる）:

  | 変数 | 8.4.13 | 5.7.44 | 5.6.51 | MariaDB 10.11.19 |
  | --- | --- | --- | --- | --- |
  | `show_create_table_verbosity` | あり（5.7.22 以降。ダンプの `SET SESSION` が通る。5.7.21 以前は B-141 でエラー 1193 を無視する） | あり（`0`） | **なし** | **なし** |
  | `explicit_defaults_for_timestamp` | 未確認 | `0` | `0` | `1` |
  | `lower_case_table_names` | 未確認 | `0` | `0` | `0` |
  | `sql_mode`（既定） | 未確認 | 厳格（`NO_ZERO_DATE` など） | `NO_ENGINE_SUBSTITUTION` だけ | 厳格（`NO_ZERO_DATE` なし） |
  | `character_set_server` | 未確認 | `latin1` | `latin1` | `utf8mb4` |
  | `have_ssl` | **なし（`Unknown system variable`）** | `YES` | `DISABLED` | `DISABLED` |
  | `tls_version` | `TLSv1.2,TLSv1.3` | `TLSv1,TLSv1.1,TLSv1.2` | **なし** | `TLSv1.2,TLSv1.3` |
  | `require_secure_transport` | あり（`0`） | あり | **なし** | あり |

  8.4 の `have_ssl` が無いので、「サーバーが TLS を持つか」は変数ではなく、**検査自身のセッションの `SHOW SESSION STATUS LIKE 'Ssl_version'` / `'Ssl_cipher'`** で判定する（TCP の 8.4 で `TLSv1.3` / `TLS_AES_128_GCM_SHA256`。Unix ソケットでは空）。
- **値の検出**（`probe` DB に、ゼロ日付、NUL を含む文字列、`TINYINT(1)` の `2`、`TIME` の `838:59:59`、`latin1` の列に入れた UTF-8 のバイト列を持つ表を作って確かめた。8.4）:
  - ゼロ日付: `d = '0000-00-00'` は、**厳格モードのセッションでは `Error 1525: Incorrect DATE value` で失敗する**。セッションを `sql_mode = ''` にすると通る（本ツールのダンプ接続は `sql_mode = ''` に固定している。10.5 節）。`d < '0001-01-01'` は厳格でも通る。`0000-00-10` のような月か日が 0 の値は `DAY(d) = 0` / `MONTH(d) = 0` で検出できた（2 行）。`DATETIME` も同じ（1 行）。
  - NUL: `LOCATE(CHAR(0), col) > 0` で検出できた（1 行）。
  - `TINYINT(1)` が 0 / 1 でない値: `col NOT IN (0, 1)` で検出できた（1 行）。
  - `TIME`: PostgreSQL 向けの出力は `interval` にするので（`writer/postgres.go`）、MySQL の範囲（`-838:59:59` から `838:59:59`）は入る。**検査の対象にしない**。
  - `latin1` の列: `s <> CONVERT(s USING ascii)` で、非 ASCII を含む行を数えられた（1 行）。`HEX(s)` は `E38182` で、**列の中のバイト列は UTF-8 のまま**である。UTF-8 かどうかの判定は B-081 の範囲（13.4 の C12）。

### 13.3 コマンドの形

```
mysqldance check [接続フラグ] [--target mysql|sqlite|postgres] [--format table|json]
                 [--no-scan] [--replace-unmappable] [--case-safe-names] [--fail-on warn|error] [--no-lock] [--jobs N] DB [DB...]
```

- **接続フラグ**（`-h` `-P` `-u` `--socket` `--password-file` `--ssl-mode` `--ssl-ca`）、`--log-level`、`--log-format`、対象 DB は、ダンプと**同じ**。出力ディレクトリ（`-o`）は要らない。ファイルを作らない。
- `--target`、`--no-lock`、`--jobs` は、**ダンプで使う予定のオプション**を渡すためにある。検査は、そのオプションでダンプしたときの結果を答える（例: `--jobs 4` で `RELOAD` がなければエラー。`--no-lock` で非 InnoDB があれば警告）。渡さなければダンプの既定と同じ（`--target mysql`、ロックあり、`--jobs 1`）。
- 出力ディレクトリの検査（既存ファイルが通常のファイルか、ファイル名の長さと大文字小文字の衝突）は、`-o` が要るので、`check -o DIR` を渡したときだけ行う（C15）。
- `--replace-unmappable`: ダンプの同じ指定。`--target sqlite` / `postgres` の C17 を **error** から **warn** にする。`--target mysql` では何も変わらない。
- `--case-safe-names`: ダンプの同じ指定。C10 の衝突を、ダンプがそのとき書くファイル名（大文字を `%XX` にしたもの）で判定する（B-286）。
- `--no-scan`: 値の検出（C09 の行の値、C11、C12、C17）をしない。省いたときは、省いたことを示す `info` を 1 行出す（B-248）。表の全行を読むのでダンプと同程度の時間がかかる。既定は行う（前もって示すのがこの機能の目的）。

### 13.4 検査する項目

重さの印: **構造** = カタログの問い合わせだけ。**値** = 表の全行を読む。「共有」は 13.7 の、ダンプと判定のコードを共有する先。

| ID | 何を調べるか | 見つかったとき（重さ。重大度） |
| --- | --- | --- |
| C01 版と方言 | `SELECT VERSION()` を `dialectFor` に渡す（ダンプと同じ関数）。方言（`mysql8` / `mysql57` / `mariadb`）と、確認した版かを報告する | 拒否される版: **error**（メッセージは `dialectFor` のもの。5.6 以前は B-095 と B-080 の後に変わる）。確認した版以外（5.7.44 以外の 5.7、5.6.51 以外の 5.6、10.11 と 11.4 以外の MariaDB）: **info**（「README の Compatibility で未確認」）。方言ごとの注意（5.7 の `int(11)` と `latin1`、MariaDB の照合順序）は **info** |
| C02 TLS | 検査自身の接続の `Ssl_version` / `Ssl_cipher`（構造）と、`--ssl-mode` の要求。変数は読める版だけ読む: `have_ssl`（8.4 には無い）、`tls_version`（5.6 には無い）、`require_secure_transport` | `--ssl-mode preferred`（既定）で、サーバーが TLS を使えず**平文になった**: **warn**（「パスワードと全行が平文で流れた。`--ssl-mode required` を付けると失敗にできる」）。接続が TLS のハンドシェイクで失敗した: **error**（C02 の診断。13.5）。`tls_version` が TLS 1.2 を含まない（`TLSv1,TLSv1.1`）: **warn**（「本ツールの下限は TLS 1.2。`--ssl-mode disabled` では平文になる。B-082 の結果を待つ」）。`require_secure_transport = ON` なのに `--ssl-mode disabled`: 接続が失敗するので C02 の診断になる |
| C03 ロック権限 | `SHOW GRANTS FOR CURRENT_USER()` から、`*.*` の `RELOAD` / `FLUSH_TABLES`（8.x）/ `ALL PRIVILEGES` を探す（構造）。判定できないとき（行の書式が読めない）は「不明」 | `--jobs` が 2 以上で権限なし: **error**（推奨: `--jobs 1`）。非 InnoDB があり（C06）、`--no-lock` なしで、権限なし: **error**（推奨: 権限を付ける、または `--no-lock`（一貫性は保証されない））。InnoDB だけで `--jobs 1`: 権限は要らない（**ok**）。不明: **unknown**（`--fail-on` では warn 扱い。「権限を判定できなかった。ロックを取って確かめることはしない」）。TiDB ではロックを取らないので、C03 を出さない（`--jobs` が 2 以上は、TiDB ではダンプが拒否する） |
| C04 `SHOW VIEW` | 全ビューに `SHOW CREATE VIEW` を実行する（読み取りだけ。構造） | 失敗（`Error 1142`）したビューを全部挙げる: **error**。推奨: 該当ビューに `SHOW VIEW` を付ける |
| C05 全列の `SELECT` と `TRIGGER` | 各表の `SHOW CREATE TABLE` の列と `information_schema.COLUMNS` の列を比べる（`checkAllColumnsVisible`）。トリガーのある DB では、`SHOW CREATE TRIGGER` が文を返すかを見る | 読めない列がある表を全部挙げる: **error**（推奨: 列の権限を付ける。ダンプはその表を部分的に出さずに止まる）。`TRIGGER` 権限がない: **error** |
| C06 非 InnoDB | `information_schema.TABLES` の `ENGINE`（構造）。`NULL` はビュー | 非 InnoDB の表を挙げる: **info**（ロックが要る旨。C03 と組む）。`--no-lock` が指定されていれば **warn**（「その表は一貫性の範囲の外」。ダンプの警告と同じ）。TiDB ではロックを取らないので、C06 を出さない |
| C07 対応しない `TABLE_TYPE` | `BASE TABLE` と `VIEW` 以外（MariaDB の `SEQUENCE` / `SYSTEM VERSIONED`。`checkTableType`） | 全部挙げる: **error**（ダンプは最初の 1 つで止まる。推奨: 対象の DB から外す。出力できない） |
| C08 `show_create_table_verbosity` | なし（**検査に出さない**。B-247） | どの版でも結果が ok になる（8.x と 5.7.22 以降はダンプが接続のセッションで 0 に固定し、5.7.21 以前、5.6、MariaDB には変数がない。版は見分けず、エラー 1193 だけ無視する。R-069）。利用者にできる対応がないので、行を出さない |
| C09 ゼロ日付とその素地 | `@@GLOBAL.explicit_defaults_for_timestamp`、`@@GLOBAL.sql_mode`（構造）。表の `COLUMN_DEFAULT` が `0000-00-00` で始まるもの（構造）。値の検査: `DATE` / `DATETIME` / `TIMESTAMP` の列で `col < '0001-01-01'` または `DAY(col) = 0` または `MONTH(col) = 0`（値。セッションは `sql_mode = ''`。13.2） | 値がある: 列ごとに件数を出す。`--target postgres`: **error**（ダンプが `is not a date PostgreSQL accepts` で止まる。推奨: `--target mysql` か `sqlite`、またはデータを直す）。`--target mysql` / `sqlite`: **info**（復元はヘッダーの `SET SQL_MODE` で通る。B-079）。`explicit_defaults_for_timestamp = OFF` かつ `sql_mode` に `NO_ZERO_DATE` がない（5.6 の既定）: **info**（「暗黙の `TIMESTAMP` の `DEFAULT '0000-00-00 00:00:00'` が出る。`--target postgres` は既定値を出さずに警告する」） |
| C10 `lower_case_table_names` | `@@GLOBAL.lower_case_table_names`（構造） | `1` または `2`: **info**（「表名は小文字、または保存された名前のまま比較される」。復元先の設定が違うと、名前の大文字小文字が合わなくなりうる）。`0` で、大文字小文字だけ違う名前の表がある（出力ファイル名が大文字小文字で衝突する）: **error**（ダンプの `output file ... collides case-insensitively` と同じ判定。C15。`--case-safe-names` を付けたときは、そのファイル名で判定する。B-286） |
| C11 `--target` に入らない値 | `--target postgres`: NUL を含む文字列（`LOCATE(CHAR(0), col) > 0`）、`TINYINT(1)` が 0 / 1 以外（`col NOT IN (0, 1)`）、`BIT(n)` の幅に収まらない値、ゼロ日付（C09 だけで出し、C11 では重ねて出さない。B-249）。`--target sqlite`: 値で入らないものは**ない**（`TEXT` にする。構造で写せないもの — ビュー、生成列、式の既定値など — はダンプの警告と同じものを C11 に出す）。`--target mysql`: なし。13.7 の方式で、実際のライタの変換に通して判定する | 件数を、表と列ごとに出す: **error**（ダンプがその値で止まる）。推奨: `--target` を変える、またはデータを直す。構造の警告（`sqlite` / `postgres` が写さないもの）: **warn** |
| C12 `latin1` の列の UTF-8 | 文字セットが `latin1` の列（基底表の、生成列でないもの）で、非 ASCII を含む値を数える（値。表ごとに 1 回の走査。`CAST(col AS BINARY) <> CAST(CONVERT(col USING ascii) AS BINARY)` の行だけ読む）。UTF-8 かどうかは、ダンプと同じ Go の `utf8.Valid` で判定する（14.4）。検出して推奨するが、ダンプは自動では切り替えない（14.3） | 14.4 の 4 つの分類で報告する: 全部が有効な UTF-8 は **warn**（`--latin1-as-utf8` を、使える場合だけ推奨）、混在は **warn**（`--latin1-as-utf8` はエラーになる）、全部が不正は **info**。非 ASCII がなければ何も出さない。重大度は `--target` で変えない。実装は B-128 |
| C13 規模 | `TABLE_ROWS` の推定行数が `largeTableRows`（50 万行）を超え、キーがない表（構造） | **warn**（ダンプの警告と同じ文言） |
| C14 対象 DB | 指定した DB の存在、システム DB（`checkNotSystem` / `checkDatabases`） | 存在しない、またはシステム DB: **error** |
| C15 出力ファイル名 | 表名と DB 名から作るファイル名の長さ（255 バイト）と、大文字小文字の衝突。`-o` を渡したとき、既存の出力ディレクトリが通常のファイルだけか（`dump.go` の判定） | **error**（ダンプが書き出しの前に失敗する判定と同じ） |
| C16 文字セットと照合順序 | 使われている `CHARACTER_SET_NAME` / `COLLATION_NAME` の一覧（構造） | **info**（事実の列挙だけ。どの復元先に入るかは README の表で示す。13.8） |
| C17 割り当てのない符号 | `hasUnassignedCodes` が真の文字集合の列（基底表の、生成列でないもの）で、`utf8mb4` を往復できない値を数える（値。表ごとに 1 回の走査で、列ごとに `COUNT(lostCheckSelect(c))`。`lostCheckSelect` はダンプが読む列そのもので、往復できるか `NULL` の値は `NULL`、往復できない値は `HEX`、`HEX` が作れない値は印 `-`（B-278、B-238）。`--target mysql` では、列ごとに、この式が `-` の値も同じ走査で数える（ダンプが止まる値）。対象の列がない表は読まない）。文字集合の一覧は MySQL 8.4 だけで作ったもの | 表、列、文字集合、件数（値は出さない）。`--target mysql`: **info**（ダンプが元のバイト列で出す）。`HEX` が `NULL` の値があれば **error**（ダンプが止まる。件数と、`max_allowed_packet` を上げる案内を出す。B-278）。`sqlite` / `postgres`: **error**（ダンプがその値で止まる。推奨: `--target mysql`、`--replace-unmappable`）。`--replace-unmappable` あり: **warn**（`?` に置き換わる） |

重大度の意味（`--format json` の `severity`）:

- **error**: このオプションでダンプすると失敗する、または検出した問題で出力が不完全になる。
- **warn**: ダンプは通るが、一貫性や互換性の保証が弱い。
- **info**: 事実と、あれば推奨。
- **ok**: 検査して問題がなかった。
- **unknown**: 権限が足りないなどで、判定できなかった（C03 の書式、読めない変数）。

### 13.5 出力の形と終了コード

- **人が読む表**（`--format table`。既定）: 標準出力に、項目 ID ごとの 1 行（`ok` / `warn` / `error` / `info` / `unknown`、対象、メッセージ）と、末尾に**推奨するオプションの一覧**（例: `--ssl-mode required`、`--jobs 1`）。ログ（`--log-level` / `--log-format`）は今まで通り標準エラー出力で、標準出力は結果だけにする（`--version` と同じ流儀）。
- **機械が読める形式**（`--format json`）: 1 行 1 検査結果の JSON Lines。各行は `{"id":"C03","severity":"error","scope":"server","object":"","message":"...","recommend":["--jobs 1"]}`。`scope` は `server` / `database` / `table` / `column`、`object` は DB・表・列の名前。
- **決定性**: 結果は ID、DB、表、列の順に並べる。時刻や接続のスレッド ID などを入れない（出力を git で管理しても、サーバーが変わらなければ同じになる）。例外は C13 で、文言はダンプの警告と同じで推定行数（`TABLE_ROWS`）を含むので、サーバーが統計を更新すると値が変わり、しきい値の近くの表は出たり消えたりする。
- **メッセージ**: ダンプのエラーと同じ文言を使う（13.7）。パスワードと `SHOW GRANTS` の行の全文（ハッシュが入る）は出さない。
- **終了コード**（`check` のみ。既存のダンプは 0 と 1 のまま）:

  | コード | 意味 |
  | --- | --- |
  | 0 | `--fail-on`（既定は `error`）以上の結果がない |
  | 1 | `--fail-on` 以上の結果がある（`error` が 1 つでもあれば、そのオプションでのダンプは失敗する。`--fail-on warn` では警告でも 1） |
  | 2 | 検査を実行できなかった（フラグの誤り、接続と認証の失敗、検査の途中の失敗） |

  CI で「ダンプの前に検査して、1 なら止める」使い方を想定している。ダンプの失敗（1）と検査の実行失敗（2）を分けるのは、スクリプトが「接続できない」と「問題を見つけた」を区別できるようにするため。
- **接続できないとき**: 検査は最初の接続から始まるので、接続の失敗は結果の 1 行（`C02` または `C01`）になる。TLS のハンドシェイクの失敗（`tls: protocol version not supported` など）や、TLS を使った接続が設定の途中で切れた `unexpected EOF` は C02 の **error** にし、版や暗号スイートの不一致で起きうるときは推奨を `--tls-min-version 1.0 --tls-legacy-ciphers` の 1 行にする（すでに指定したフラグは勧めず、両方指定済みなら TLS の推奨を出さない。`--tls-min-version 1.3` は `--tls-legacy-ciphers` と併用できず、残るフラグもないので推奨を出さず、本文には下限が 1.3 であることと `--ssl-mode disabled` が平文でパスワードと全行を流すことを書く。それ以外では本文に、これらのフラグで安全性が下がることと、`--ssl-mode disabled` が平文でパスワードと全行を流すことを書く）。証明書の検証の失敗には版を下げる推奨を出さず、今までどおり `--ssl-mode disabled` を推奨する。**平文に黙って落とさない**（再試行しない。R-006 と同じ）。認証の失敗は C01 の前の、検査を実行できなかったもの（終了コード 2）。

### 13.6 検査が読み取りだけで、サーバーの状態を変えない保証

検査は、次の 4 つで保証する。

1. **許可する文を限る**: 検査の接続が送る文は、`SELECT`、`SHOW`、`SET SESSION`（セッションだけの変数。ダンプの `pinSession` と同じもの）、`START TRANSACTION READ ONLY`、`ROLLBACK` だけ。`FLUSH`、`LOCK TABLES`、`UNLOCK TABLES`、`SET GLOBAL`、`INSERT` / `UPDATE` / `DELETE` / DDL は送らない。**ロックを取らない**: `FLUSH TABLES WITH READ LOCK` は権限の確認にも使わない（13.2。他のセッションの書き込みを止めるため）。権限は `SHOW GRANTS` で読む。
2. **サーバーに書き込みを拒否させる**: 検査の接続は `START TRANSACTION READ ONLY` で始める。書き込みの文があれば、サーバーが拒否する。`START TRANSACTION READ ONLY` が通るかは、B-122 で実機で確かめた（確認日: 2026-11-30、`TestInspectStartTransactionReadOnly`）: MySQL 5.6.51、5.7.44、8.0、8.4、MariaDB 10.11.19、11.4.13 の**全部で通り**、その中の `INSERT` は `Error 1792: Cannot execute statement in a READ ONLY transaction` で拒否された。実装（`source.Inspect`）は、この文が構文エラー（1064）になるサーバーでは、トランザクションを省いて 1 と 3 だけで保証する（確かめた版では 5.5 だけで起きる）。TiDB はこの文を noop の機能として `Error 1235` で拒否するので、サーバーが TiDB で 1235 のときだけ、同じように警告して省く（B-254。TiDB では書き込みをサーバーが拒否せず、1 の許可リストだけが残る。TiDB でないサーバーの 1235 はエラーのまま。TiDB v8.5.7 で確認、確認日: 2026-12-24）。1 は `source/guard.go` の `checkReadOnlyStatement` が、文を送る前に確かめる（許可リストにない文は、サーバーに届かずにツールの中で拒否される）。許可リストは、`SELECT`（`INTO OUTFILE` / `DUMPFILE`、`FOR UPDATE` / `FOR SHARE` / `LOCK IN SHARE MODE`、`GET_LOCK` などのロックの関数を含まないもの）、`SHOW`（ロックの関数を含まないもの）、`ROLLBACK`、`SET SESSION ...` / `SET NAMES ...` / `SET TIME_ZONE ...`（`GLOBAL` / `PERSIST` を含まないもの）、`START TRANSACTION READ ONLY`。セミコロンと、コメント（`/*`、`--`、`#`）は拒否する。`SELECT` と `SHOW` は、バッククォートの識別子の中身を除いた文を、記号とロックの形の両方について調べる（B-272。サーバー由来の名前が文に入るのはバッククォートの中だけで、値は `?` で渡すため）。文字列の中身は除かずに調べる。`SELECT` と `SHOW` では、バッククォートで囲んだ名前の直後（空白・改行を挟んでもよい）の `(` を、関数名を問わず拒否する（`` `sleep`(1) `` も関数の呼び出しになるため。B-285）。閉じていない引用符は拒否する。文字列の中の `\` も拒否する（文字列がどこで終わるかが `sql_mode` で変わるため）。文字列の中の `` ` `` も拒否する（`check` の文にはないので、厳しい側にする）。`SET`、`START`、`ROLLBACK` は元の文を調べる。
3. **テストで文を検査する**: ドライバの前に文を記録するラッパー（`database/sql/driver` の `Connector` を包む）を置き、検査が送った**全ての文の先頭の語**が、1 の許可リストにあることを、統合テストで確かめる。MySQL なしの単体テストでは、ラッパーに偽のドライバをつないで同じ検査をする。
4. **サーバー側のカウンタで確かめる**（B-241）: 検査の終わりに、同じセッションの `SHOW SESSION STATUS LIKE 'Com_%'` のうち、書き込み・ロック・権限・`FLUSH` などの名前を固定した一覧（`Com_flush`、`Com_lock_tables`、`Com_insert`、`Com_update`、`Com_delete`、`Com_grant` など。サーバーにない名前があれば失敗）と、`Com_create_*`、`Com_drop_*`、`Com_alter_*`（サーバーにある分）が 0 で、`Com_select` が 0 より大きいことを、統合テストで確かめる（ラッパーが見落とした文を、サーバーの数え方で捕まえる）。`inspect` のセッションは、`ROLLBACK` の直前にテストだけが使う差し込み口（`InspectOptions.atEnd`）で読む。`OpenCheckSnapshot` のセッションは、C11 と同じ読み出しの後に読む（`inspect_comcounters_itest_test.go`）。本番の `check` が送る文は変わらない。2 つのテストは MySQL 5.6.51、5.7.44、8.0、8.4、MariaDB 10.11、11.4 で通った（確認日: 2026-12-24）。

さらに、**統合テストは `SELECT` と、必要な `SHOW VIEW` だけを持つ読み取り専用のアカウント**で `check` を通す（そのアカウントで検査が最後まで走ることが、書き込みの権限を使っていない証拠になる）。ダンプの特権テスト（R-073）と同じように、アカウントは DB 名ではなく固定の短い名前で作る。

値の検査（C09、C11、C12、C17）は表の全行を読むが、読み取りだけで、ダンプと同じく `READ ONLY` のトランザクションの一貫した読み取り（InnoDB）で行う。ロックは取らないので、非 InnoDB の表は検査中の更新が見えうる（検査は目安であって、一貫性の保証は求めない）。

### 13.7 ダンプとの判定の共有

**原則: 判定は 1 か所に置き、ダンプと検査の両方がそれを呼ぶ。** 検査だけの判定を別に書くと、ダンプが失敗するのに検査は通る、またはその逆になる（決定性の考え方と同じく、2 つの実装は必ずずれる）。

方式: 今は判定がその場で `error` を返す（`checkTableType`、`checkAllColumnsVisible` など）。これを、**結果の列（`Finding`: ID、重大度、対象、メッセージ、推奨）を返す関数**に分け、ダンプは「`error` が 1 つでもあれば、その先頭のメッセージのエラーを返す」薄い包みにする。検査は全部を集めて表示する。メッセージ本文は変えないので、ダンプのエラーメッセージと既存のテストは変わらない。

| 項目 | 今ある判定の場所 | 共有のしかた |
| --- | --- | --- |
| C01 | `dialect.go` の `dialectFor` | そのまま呼ぶ |
| 検査の接続の設定 | `connect.go` の `pinSession`、`dialect.session` | 検査の接続も同じ設定を使う（読む値の見え方がダンプと同じになる） |
| C03 | `connect.go` の `lockGlobal` のメッセージ（`RELOAD`）、`startParallel` の文言 | 権限の説明を定数にして、検査とダンプで同じ文を使う。`FLUSH_TABLES`（13.2）は別件（13.9） |
| C04 | `dialect.go` の `viewDefinitions`（空の定義）、`SHOW CREATE VIEW` | 全ビューを集める版を足し、ダンプは最初の 1 つを返す |
| C05 | `catalog.go` の `checkAllColumnsVisible`、`triggers.go` | 同上 |
| C06 | `connect.go` の `firstNonInnoDB`、`catalog.go` の `Tables` の警告 | 「最初の 1 つ」を「全部」にした版を足す |
| C07 | `catalog.go` の `checkTableType` | 同上 |
| C10、C15 | `dump.go` のファイル名の長さと衝突の判定、`naming` | 検査から呼べる関数に出す（`-o` なしでもファイル名の判定だけ走らせる） |
| C11 | `sqlvalue.PostgresLiteral`、`writer/postgres.go` の名前と型の判定 | **行を読んで、ダンプと同じライタの変換に通す**（出力は捨てる）。SQL の述語（13.2 で確かめた `LOCATE(CHAR(0), ...)` など）は、速くするための前段として足せるが、判定の正はライタ |
| C17 | `charset.go` の `hasUnassignedCodes`、`lostCheckSelect` | ダンプが行と一緒に読む式を、そのまま `COUNT` / `SUM` で数える |
| C13、C14 | `catalog.go` の `largeTableRows`、`connect.go` の `checkNotSystem`、`checkDatabases` | そのまま呼ぶ |
| C02 | `tls.go` の `ValidateSSL`、`tlsConfig` | 同じ関数でフラグを検査する |

C11 を「ライタの変換に通す」方式にすると、検査の遅さの原因（全行を読む）と引き換えに、**ダンプが止まる値と検査が示す値が必ず一致する**。もう 1 つの案は、ダンプの `dump.Run` に `DryRun`（ファイルを書かない）を足して、検査の値の部分を「`DryRun` で `--target` を走らせる」にすることである。ダンプの全経路（書き出しの前の検査を含む）が検査に入るので判定は最も揃うが、`dump` の調停に「書かない」分岐が増える。**推奨は、前者（ライタの変換だけを呼ぶ）。** 後者は、C15 の判定をダンプと揃える必要が出た段階で足す。

### 13.8 復元先の検査を本ツールで扱わない理由と、README が示す範囲

本ツールは**復元先に接続しない**。理由は次のとおり。

- 出力はファイルで、復元は `mysql` クライアント、`docker-entrypoint-initdb.d`、`psql`、`sqlite3` が別に行う。復元先の版、設定（`sql_mode`、照合順序、`lower_case_table_names`）、既存のデータは、復元するときにだけ決まる。ダンプの時点に存在するとは限らない。
- 復元先の接続情報を持たせると、認証情報の扱い（保存先、ログ、権限）が増える。復元先が空とは限らず、`DROP TABLE IF EXISTS` を含むファイルを流す前に接続させるのは、誤った接続先への事故に近づく。
- 復元先の版の違いは、実機で確かめて**記録する**のが確実である（B-037 の MariaDB、B-039 の 5.7、B-079 の 5.6、B-068 の PostgreSQL）。検査の問い合わせで推定すると、README の表の「Tested」の基準（テストか設計書 11 節の記録の裏が取れている）を満たさない判定が出る。

代わりにやること:

1. **読み出し元の検査で、復元で困る値と構造を前もって示す**（C09、C11、C12、C16）。`--target postgres` で入らない値は、復元先の PostgreSQL に接続しなくても、読み出し元のデータとライタの規則から決まる。
2. **README の「Compatibility」の表（B-067）が、出力 × 復元先の版を示す**。この表が、復元先について本ツールが言える範囲の全てである。検査は、C01 の方言と C16 の照合順序の一覧で、利用者がこの表のどの行を見ればよいかを示す（例: 「ソースは MySQL 8.4。`utf8mb4_0900_ai_ci` を使っている」→ 表の「MariaDB には復元できない」を読む）。検査が表を内蔵して、「この組み合わせは失敗する」と断定することは、**この案には入れない**（表と内蔵のデータが 2 つの正になるため）。要るかどうかは、検査を使った結果を見てから別に決める。
3. 復元ファイルの先頭の固定ヘッダー（`sql_mode`、`FOREIGN_KEY_CHECKS` など。10.5 節）は、復元先の既定に依存しないために既にある。これも復元先を検査しないための設計である。

### 13.9 実装の分け方（案）と、別件

実装は、この案を見てから別項目にする（この項目では積まない）。分け方の案:

1. `Finding` と、ダンプの判定を「結果の列を返す関数 + 先頭を返す包み」に分ける。**動作は変えない**。ダンプの既存のテストが通ることが条件（13.7）。
2. `check` の骨組み: 接続、C01、C02、C14、表と JSON の出力、終了コード（13.5）。読み取りだけの保証（13.6）のテストを同時に入れる。
3. 構造の検査: C03 から C07、C10、C13、C16（C08 は出さない）。
4. 値の検査: C09、C11（`--target postgres` と、構造の警告）、`--no-scan`。
5. C12 は B-081 の後。TLS の診断（C02 の下限の部分）は B-082 の後。5.6 を拒否しない（B-095）後は、C01 の方言の表に 5.6 を足す。
6. C15（`-o` つき）は、必要になったときに。

この調査で見つけた別件（コードの変更なので、この項目では扱わない）: FTWRL の権限の不足のメッセージと README が `RELOAD` だけを挙げていて、8.4 では `FLUSH_TABLES`（動的権限）でも通る（13.2）。B-104 に積んだ。

## 14. `latin1` の列に入った UTF-8 の扱いの設計案（B-081）

この節は**案**であり、コードは変えていない。`latin1` と宣言された列に、UTF-8 のバイト列がそのまま入っているデータ（古いシステムでは珍しくない）を、本ツールがどう扱うかを決める。

### 14.1 問題の形

古いアプリは、接続の文字セットを `latin1` にしたまま UTF-8 の文字列を送ることがある。サーバーは「`latin1` の文字が来た」と解釈して、**バイト列を変えずに**列に入れる。列の宣言は `latin1` だが、実体は UTF-8 である。本ツールは `SET NAMES utf8mb4` で読むので、サーバーは宣言どおりに `latin1` の各バイトを 1 文字として `utf8mb4` に変換して返す。`E3 81 82`（`あ`）は、3 文字の `ã`、U+0081、`‚` になり、ファイルには二重エンコードの文字列が書かれる。

ツールの動作は宣言に対しては正しい。間違っているのは宣言のほうである。そのため、検出も対処も「宣言と実体のずれを、利用者が知っていることを前提に、正す」形になる。

### 14.2 実機で確かめたこと

確認日: 2026-11-12。`mysql:8.4`（8.4.13）。`mysql` クライアントと、現在のバイナリ（`origin/main` の a4e3e77）で確かめた。5.7、5.6、MariaDB では**確かめていない**（14.8）。コードは変えていない。

テーブル（`latin1` の DB と表。`s`、`c`、`x` は `latin1` の `VARCHAR` / `CHAR` / `TEXT`、`u` は `utf8mb4`）に、バイト列を直接入れた（`0x..` の 16 進リテラルは、文字セット変換なしでそのまま列に入る）。

| id | 入れたバイト列（`s`） | 意味 |
| --- | --- | --- |
| 1 | `68656C6C6F` | ASCII |
| 2 | `E38182E38184E38186` | UTF-8 の `あいう` |
| 3 | `C3A9` | UTF-8 の `é` |
| 4 | `E9` | 本物の `latin1` の `é` |
| 5 | `F09F9880` | UTF-8 の 4 バイト文字（`😀`） |
| 6 | `61E38182E9` | UTF-8 と `latin1` が混ざった文字列 |
| 7 | `8093` | `cp1252` の `€` と `“`（UTF-8 としては不正） |
| 8 | `NULL` | |

**1. 現在のバイナリの出力と、復元の結果**

- `--target mysql` のデータファイルには、id 2 が `'ã‚ã„ã†'`（U+0081 を含む。以下も同じ）、id 3 が `'Ã©'`、id 5 が `'ðŸ˜€'` と書かれた。`u` 列（`utf8mb4`）は `'あいう'` のまま。ファイルは人間には読めないが、バイトは決定的である。
- **同じスキーマ（`latin1` の列）に復元すると、8 行全部がバイト単位で元と一致した**（`HEX` で比較）。ファイルの `utf8mb4` の文字を、復元先のサーバーが `latin1` に戻すとき、変換は元のバイトに戻る。バイト `0x01` から `0xFF` の 255 個を 1 つずつ入れた表（`cp1252` で未定義の `0x81`、`0x8D`、`0x8F`、`0x90`、`0x9D` を含む）でも、ダンプして復元した結果が一致した。**つまり、今の既定の出力は、`latin1` の列のまま復元する限り、壊れない**。
- 復元先の列が `utf8mb4` だと（スキーマを `utf8mb4` に書き換えて復元した）、二重エンコードのまま保存された。id 2 の `s` は `C3A3C281E2809AC3A3C281E2809EC3A3C281E280A0` になり、元の `E38182E38184E38186` ではない。id 5 は `C3B0C5B8CB9CE282AC`。本物の `latin1` の id 4 は `C3A9` で正しい。
- `--target sqlite` と `--target postgres` は、スキーマに文字セットを持たない（`TEXT` と `varchar(50)`）。同じ二重エンコードの文字列が、そのまま書かれた。**これらのターゲットでは、`latin1` のまま復元する道がない**ので、今の出力は壊れた文字になる。警告は出ない。

壊れ方をまとめると、**列を `latin1` のまま MySQL に戻すだけなら問題は起きず、`utf8mb4` に移す、SQLite か PostgreSQL に移す、ファイルを人が読む、のときに起きる**。

**2. バイト列を保つ読み方**（`SET NAMES utf8mb4` のセッション。サーバーが送るバイトを `od` で見た。id 2、4 の `s`）

| 読み方 | id 2 | id 4 |
| --- | --- | --- |
| 今（既定の読み） | `C3A3 C281 E2809A ...`（二重エンコード） | `C3A9` |
| `CAST(s AS BINARY)` | `E38182E38184E38186` | `E9` |
| `SET character_set_results = binary`、`s` | `E38182E38184E38186` | `E9` |
| `SET character_set_results = NULL`、`s` | 同上 | 同上 |
| `SET character_set_results = latin1`、`s` | 同上 | 同上 |
| `CONVERT(CAST(s AS BINARY) USING utf8mb4)` | `E38182E38184E38186` | **`NULL`**（警告 1300 `Invalid utf8mb4 character string: 'E9'`） |

- `character_set_results = binary` は、`utf8mb4` の列（`u`）も `utf8mb4` のバイトのまま返す（id 2 は `E38182...`、id 4 は `C3A9`）。`latin1` に変えると、`utf8mb4` の列の `あ` は `3F`（`?`）に化ける。**接続全体の設定でなく、列ごとの読み方を選ぶ必要がある**。
- `CAST(s AS BINARY)` が一番単純である。列ごとに選べて、サーバーの版に依存する関数を使わず、生のバイトが Go に届く。UTF-8 かどうかの判定は Go の `utf8.Valid` でできる。
- `CONVERT(... USING utf8mb4)` は、不正なバイト列で**エラーにならず `NULL` を返す**（警告だけ）。元の `NULL` と区別できないので、値の読み出しには使わない。検出の集計（14.4）では、`IS NULL` で数えるために使える。
- `ORDER BY` は今も `CAST(col AS BINARY)`（`orderByClause`）なので、並びは生のバイト順である。読み方を変えても、ファイルの行の順序は変わらない。

**3. 復元側で、正しい文字になる条件**

| 復元の形 | 結果（8.4） |
| --- | --- |
| `utf8mb4` の文字列 `'あいう'` を、`latin1` の列に、ファイルのヘッダー（`SET SQL_MODE='NO_AUTO_VALUE_ON_ZERO'`。厳格モードでない）で入れる | **警告 1366 だけで、`3F3F3F`（`???`）になる。データが静かに失われる**。`STRICT_ALL_TABLES` を足すと `ERROR 1366` で止まる |
| `0xE38182...`（16 進リテラル）、`_binary 0x..`、`_latin1 0x..` を `latin1` の列に入れる | バイト列がそのまま入る |
| 列を `utf8mb4` にして `'あいう'` を入れる | `E38182E38184E38186`。正しい |
| 既存の表を `ALTER TABLE ... CONVERT TO CHARACTER SET utf8mb4` | **二重エンコードになる**（`C3A3C281...`）。サーバー側の直し方としては誤りである |
| 既存の表を `VARBINARY` にしてから `MODIFY ... utf8mb4` | `あいう`。正しい（バイトを付け替える） |

**一番大きいのは 1 行目である。文字列を `UTF-8` のテキストで書き出すなら、列の宣言も `utf8mb4` に変えなければならない**。宣言を `latin1` のまま、テキストだけ正しくすると、復元は静かにデータを壊す。ヘッダーの `sql_mode` が非厳格なためである（10.5 節で決めた固定のヘッダーを変えるのは、この問題の解ではない）。

**4. 列の宣言と同じ扱いになるもの**

`latin1` の列の `DEFAULT`、`COMMENT`、`ENUM` / `SET` のメンバーに UTF-8 のバイトを入れた表（`SET NAMES latin1` で作った）では、`SHOW CREATE TABLE`、`COLUMN_DEFAULT`、`COLUMN_COMMENT`、`COLUMN_TYPE` のすべてが、値と同じ二重エンコードの文字列（`'ã‚'`、`HEX` で `C3A3C281E2809A`）で返った。`latin1` のまま復元すれば戻る。`utf8mb4` に付け替えるなら、これらも付け替える必要がある。インデックスの接頭辞（`KEY k (s(5))`）は、`latin1` では 5 バイト、`utf8mb4` では 5 文字になる。

**5. 検出で分かる範囲**（14.4 の集計問い合わせを、上の表で流した）

```sql
SELECT COUNT(*) AS non_ascii,
       SUM(CONVERT(CAST(s AS BINARY) USING utf8mb4) IS NOT NULL) AS valid_utf8,
       SUM(CONVERT(CAST(s AS BINARY) USING utf8mb4) IS NULL) AS invalid
FROM b081.t WHERE s <> CONVERT(s USING ascii)
```

結果は `non_ascii = 6`、`valid_utf8 = 3`、`invalid = 3`（id 2、3、5 が有効、4、6、7 が不正）。NULL の行は `WHERE` で除かれる。

**注記（B-128、2026-12-22）:** `IS NULL` で数えるこの SQL は、`sql_mode = ''`（`check` のセッション）では成り立たない。不正なバイト列に `NULL` が返らないためである（14.4）。

### 14.3 決めること

**【決定】既定は変えない。** 理由:

1. 既定の出力は、列を `latin1` のまま MySQL へ戻す限り、バイト単位で正しい（14.2 の 1。255 バイトの往復でも確認した）。
2. 既定を変えると、すでに git で管理している出力の全行が変わる。「差分の局所性」と、利用者の履歴を壊す。
3. UTF-8 かどうかを、ダンプが勝手に決めてはならない（14.4。決められない場合がある）。

**【決定】利用者が列を指定する、オプトインの `--latin1-as-utf8 SPEC` を足す案を推す。**

- `SPEC` は `DB.TABLE.COLUMN` の形で、各部分に `*` を使える（`*.*.*` は全部の `latin1` の列）。繰り返して指定できる。**【決定（B-125）】表の名前や列の名前に `.` が含まれるときは、最初の実装では指定できない。** 分け方は `--exclude-table` と同じ規則（DB 名は最初の `.` まで、列名は最後の `.` から後ろ、表名は残り）で、`.` を含む DB 名と列名は書けない（表名の `.` は書ける）。別の指定の形は、必要が出てから決める。`*` は部分全体だけを表し、`a*` のような部分一致の書き方はない。名前が `*` だけの DB・表・列も、ワイルドカードになるので指定できない。
- 指定は、その列を「`latin1` と宣言されているが、実体は UTF-8」とみなす宣言である。

指定された列の扱い:

- **読み**: `CAST(col AS BINARY)` で生のバイトを読む。Go で `utf8.Valid` を調べる。**不正なバイト列があればエラーにする**（表、列、行のキーの値（キーがなければ行の位置）を示す）。値ごとに「不正ならそのまま」とはしない。「黙って落とさない」「黙って文字を変えない」ため。
- **値の書き**: 有効な UTF-8 のバイト列を、`utf8mb4` の列の値と同じ書き方（`quote`）で書く。
- **スキーマ（`--target mysql`）**: その列の `CHARACTER SET latin1 COLLATE ...` を `CHARACTER SET utf8mb4 COLLATE ...` に書き換える（14.5 の対応表）。**値だけ変えて、スキーマを変えないことはしない**（14.2 の 3 の 1 行目。データが静かに失われる）。テーブルの既定の文字セット（`DEFAULT CHARSET=latin1`）は変えない。指定していない列と、新しく足される列のためである。
- **`DEFAULT`、`COMMENT`、`ENUM` / `SET` のメンバー**: 指定された列に非 ASCII があれば、最初の実装では**エラーにする**（「対応していない」）。`information_schema` の `COLUMN_DEFAULT`、`COLUMN_COMMENT`、`COLUMN_TYPE` で非 ASCII を検出できる。付け替える実装は、必要が出てから。
- **`--target sqlite` / `postgres`**: スキーマに文字セットがないので、スキーマは変わらない。値だけ UTF-8 のテキストになる。`DEFAULT` 等の扱いは同じ。
- **指定が何にも一致しない、`latin1` 以外の列に一致した**: エラーにする（指定の間違いを黙って無視しない）。`*` が `latin1` 以外の列に当たったときは、その列を飛ばす（`*` は「`latin1` の列」を意味する）。`latin1` の列が 1 つもなければ、エラーにする。

**【却下】検出して自動で切り替える（`auto`）。** 1 行の新しい行が不正なバイトを持っただけで、その列のスキーマと全行の表現が変わる。差分の局所性に反し、データを足すだけで出力の形が変わる。検出は `check`（C12）の報告に使う（14.4）。

**【却下】スキーマを `latin1` のまま、バイト列を 16 進リテラル（`0xE38182...`）で書く。** 復元は正しい（14.2 の 3）が、今の既定の出力も `latin1` のまま復元すれば正しいので、得るものがない。SQLite と PostgreSQL では使えず、ファイルの可読性も下がる。

**【却下】全体に効くフラグ（`--latin1-as-utf8` だけ）。** 同じ DB に、実体が UTF-8 の列と本物の `latin1` の列が混在することがある（14.2 の id 4 と id 6）。指定は列の単位にする。`*.*.*` を指定すれば全体と同じになる。

### 14.4 検出（`check` の C12）

`check` は、表ごとに 1 回の走査で、どれかの `latin1` の列に非 ASCII を含む行だけを読み、列ごとに Go で数える（値の検査なので、`--no-scan` で省く）。判定はダンプと同じ `utf8.Valid` である（13.7 の「判定は 1 か所」）。行は `CAST(col AS BINARY) <> CAST(CONVERT(col USING ascii) AS BINARY)`（照合順序に左右されないバイト列の比較）で絞り、`CAST(col AS BINARY)` で読む。

**サーバー側の `CONVERT` では判定できない（B-128、2026-12-22 の実機確認）。** `CONVERT(CAST(s AS BINARY) USING utf8mb4) IS NULL` は、`sql_mode = ''` では使えない。MySQL 5.5 / 5.6.51 / 5.7.44 / 8.0 / 8.4 と MariaDB 10.11 / 11.4 のどれも、不正なバイト列（`E9`、`C328`、`C0AF`、`F4908080`、`82A0`、`E381` など）に `NULL` を返さなかった（MySQL は空文字列、MariaDB は `?` 入りの文字列。サロゲート `EDA080` は、5.x と MariaDB ではそのまま返り、8.0 / 8.4 は空文字列）。

例の行のキーは、最大 5 件を、ダンプと同じキー順で出す。一意キーがない表、キーに `latin1` の列・生成列・読めない列がある表、キー列か対象列に `@mask:` のタグがある表は、件数だけにする。`--latin1-as-utf8` は、全部が有効な列で、SPEC で書ける名前（`.` を含む DB 名と列名、`*` だけの名前は書けない）のときに、`--target sqlite` / `postgres` では常に、`mysql` では MySQL 8.0 / 8.4 だけで推奨する。

結果を 4 つに分ける:

| 分類 | 条件 | 報告 |
| --- | --- | --- |
| 非 ASCII なし | `non_ascii = 0` | 何も出さない |
| 全部が有効な UTF-8 | `invalid = 0` かつ `non_ascii > 0` | **warn**: 「実体は UTF-8 の可能性が高い。`utf8mb4` の列や SQLite / PostgreSQL に移すなら `--latin1-as-utf8 DB.TABLE.COLUMN` を使う」。`non_ascii` の件数と、例のキー（最大 5 件）を示す |
| 全部が不正 | `valid_utf8 = 0` かつ `non_ascii > 0` | **info**: 宣言どおりの `latin1`（または `cp932` などの別の文字コード）の可能性が高い。何もしなくてよい |
| 混在 | `valid_utf8 > 0` かつ `invalid > 0` | **warn**: 「UTF-8 と別の文字コードが混ざっている。`--latin1-as-utf8` はエラーになる。データを直すか、列を指定しない」。件数と、不正な行の例のキー（最大 5 件）を示す |

**検出で分からないこと**（報告の文言に入れる）:

- **全部が有効な UTF-8 でも、実体が本物の `latin1` のことがある**。たとえば本物の `latin1` の `Ã©`（`C3 A9`）は、UTF-8 としても有効（`é`）である。自然な文章では偶然に有効になることは少ないが、短い値だけが入った列では見分けられない。件数が多いほど確かで、少ないときは「可能性」とだけ言う。
- **不正なバイトが 1 つでもあれば、その値は UTF-8 ではない**ことは確実である。
- 実体が UTF-8 以外の文字コード（`cp932` / `Shift_JIS`、`EUC-JP` など）の列は、不正と分類される。この案は UTF-8 だけを扱う（`cp932` / `EUC-JP` への拡張は 14.9）。
- すでに二重エンコードされたデータ（過去の誤った移行の結果）は、有効な UTF-8 と分類され、直すと「正しい二重エンコードの文字」になる。検出できない。

ダンプ本体は、この集計をしない（全行の追加の読み出しになる）。ダンプのログに「`check` で調べられる」と足す案も、ログが増えるので入れない。案内は README に書く。

### 14.5 `--target mysql` のスキーマの書き換え

指定された列の `COLLATE` の対応（`latin1` → `utf8mb4`）:

| `latin1` の照合順序 | `utf8mb4` の照合順序 | 理由 |
| --- | --- | --- |
| `latin1_swedish_ci`（`latin1` の既定） | `utf8mb4_general_ci` | 5.5.3 以降のすべての MySQL と MariaDB にある。`utf8mb4_0900_ai_ci`（8.0 以降）は MariaDB と 5.7 にない |
| `latin1_general_ci` | `utf8mb4_general_ci` | |
| `latin1_bin` | `utf8mb4_bin` | |
| それ以外（`latin1_general_cs`、`latin1_german1_ci`、`latin1_german2_ci`、`latin1_danish_ci`、`latin1_spanish_ci`） | **エラー** | 対応する照合順序がなく、並びと一致の規則が変わるため |

- 照合順序は、ファイルの並びには関係しない（`ORDER BY` はバイト順）。ただし**復元後の一意キーの一致の規則は変わる**。`latin1_swedish_ci` が文字化けの文字（`ã` など）に対して決めていた一致が、本物の文字に対する `utf8mb4_general_ci` の一致に変わるので、元で別の値だったものが同じ値になり、復元が重複エラーで止まることがある。止まるのであって、静かには壊れない。
- 長さの上限: `VARCHAR(n)` は、`latin1` では n が 65535 バイト以内、`utf8mb4` では 4n が 65535 バイト以内（n は 16383 文字まで）。`latin1` の `VARCHAR(20000)` は復元でエラーになる。インデックスの長さの上限（古い行形式の 767 バイトなど）も 4 倍になる。**どちらもエラーで止まる**（静かには壊れない）。
- SHOW CREATE の書式: 8.0 / 8.4 では、テーブルの既定と同じ文字セットの列に `CHARACTER SET latin1 COLLATE latin1_swedish_ci` が書かれるのは、列に明示して宣言した場合だけで、引き継いだ列では句が省かれる（14.8 の 2026-12-05 の確認）。書き換えは、句を足す場合を含む。5.7 などの書式は未確認。

**実装（B-127）**:

- 書き換えるのは、列の行（`` `列名` `` + 空白 + `COLUMN_TYPE` で始まるもの）の、型の直後だけ。直後が `CHARACTER SET latin1 COLLATE x`、`COLLATE x`、句なしのどれでも、`CHARACTER SET utf8mb4 COLLATE <対応する照合順序>` にする。`x` は `information_schema.COLUMNS.COLLATION_NAME` と一致しなければならず、先頭が一致しない行、ほかの形の句、見つからない列、2 回出る列はエラーにする（形を読み違えたまま黙って通さない）。型の後ろの文字列（`DEFAULT`、`COMMENT`）と、テーブルの `DEFAULT CHARSET=latin1` は変えない。
- 対応するのは MySQL 8.0 と 8.4 だけ。それ以外の版（5.7、5.6、MariaDB、TiDB、8.1〜8.3、9.x）で `--target mysql` と組むとエラー。判定はサーバーに接続した後、出力先に触る前（`SELECT VERSION()` の文字列から）。
- 出力先に触る前に次をエラーにする（すべてまとめて報告する）: 対応表にない照合順序、指定した列の `DEFAULT` / `COMMENT` / `ENUM`・`SET` の非 ASCII（列だけを示し、値は出さない）、書き換える列を直接または別の生成列を通して参照する `latin1` の生成列（`GENERATION_EXPRESSION` の `` `列名` `` の検索で判定する。誤検出はエラーになるだけ）、片側だけが書き換わる外部キーの列の組と、参照先の表がダンプに含まれない外部キー（子の表を除外した場合は、その外部キーが出力されないので対象外。`--no-data` の表は指定の対象でないので、その表と外部キーでつながる列は書き換えられない）。

### 14.6 決定性と差分の局所性

- 指定された列のスキーマの書き換えは、列の定義と指定だけで決まる（データに依存しない）。
- 値の書き方は、その値のバイト列だけで決まる（行の位置や件数に依らない）。1 行のデータの変更は、その行の変更だけになる。
- 不正なバイトの行は、スキーマを変えずに**エラー**になる。データの追加で、出力の形が変わらない。
- `INSERT` の区切りは行の内容のハッシュで決まる（4.2 節）。指定した列の値の文字が変わると、その行の区切りの判定も変わる。これは、フラグの指定を変えたときだけの一度きりの差分である。
- キーのない表のメモリ上の整列（`EachRow`）は、MySQL のリテラルの文字列の順なので、フラグを付けると並びが変わりうる。付けても同じ入力には同じ出力になる（決定性は保たれる）。

### 14.7 実装の分け方（案）

実装は、この案を見てから別項目にする（この項目では積まない）。分け方の案:

1. 指定の解析と、指定の検証（`DB.TABLE.COLUMN`、`*`、一致なしのエラー、`latin1` 以外のエラー）。
2. 読みと値の書き（`CAST(col AS BINARY)`、`utf8.Valid`、エラーの文言）。`--target sqlite` と `postgres` を含む。統合テストは、14.2 の表（id 1 から 8）を入れた DB を使う。
3. `--target mysql` のスキーマの書き換え（14.5 の対応表、`DEFAULT` / `COMMENT` / `ENUM` の非 ASCII のエラー）。
4. `check` の C12（14.4）。13.9 の 5 の順（`check` の骨組みの後）。
5. README: 「The output」の節に、このフラグと、14.2 の 3 の表（サーバー側の直し方。`CONVERT TO` は二重エンコードになる）を書く。

### 14.8 確認していないこと

- 5.7、5.6、MariaDB での挙動（読み方の表、復元の表）。8.4 と同じと推測しているだけで、「Tested」にしてはならない。`--target mysql` のスキーマの書き換えは、これらの版（と TiDB、8.1〜8.3、9.x）ではエラーにして通さない（B-127）。
- `SHOW CREATE TABLE` が、テーブルの既定と同じ文字セットの列の `CHARACTER SET` を省く版（14.5）。
- `utf8mb3` の列に入った別の文字コード、`latin1` 以外の文字セット（`latin2`、`sjis`、`cp932` など）の列に入った UTF-8。
- `--latin1-as-utf8` の読みと値の書き（B-126、14.7 の 2）は、MySQL 8.0 / 8.4 と、PostgreSQL 14〜18（MySQL 8.4 を読み元にして復元）の統合テストで確かめた（2026-12-01）。5.7.44、5.6.51、MariaDB 10.11 は `task test:integration:mariadb` / `mysql57` / `mysql56` の全スイートを流し、latin1 のテスト（`Latin1`）は落ちなかった。ただし、どのタスクも別の既存テストが落ちて（MariaDB は `TestMaskDumpJSONPaths` など、5.7 は `TestSQLiteRoundTrip` など、5.6 は `TestStrictColumns` など。このフラグを使わないテスト）終了コードは 0 でなく、MariaDB 11.4 は 10.11 の失敗で実行されていない。そのため、これらの版は「Tested」にしない（README の「Compatibility」は変えていない）。`--target mysql` との組み合わせは、B-127 でスキーマの書き換えを入れて、MySQL 8.0 / 8.4 だけに許した。
- `--latin1-as-utf8` のスキーマの書き換え（14.7 の 3）は B-127 で実装した（2026-12-06）。MySQL 8.0 と 8.4 の統合テスト（`task test:integration`。8.0 のダンプを 8.4 に復元し、8.4 のダンプは同じ 8.4 に復元する）で、3 つの形の列が 14.5 の対応表どおりに `utf8mb4` になり、値（`HEX`）が元の UTF-8 のバイト列のまま復元され、指定していない `latin1` の列は元のままであること、エラーにする場合（非 ASCII、生成列、外部キー、対応表にない照合順序）が出力先に触る前に止まることを確かめた。8.0 / 8.4 以外の版での拒否は、`task test:integration:mariadb` / `mysql57` / `mysql56` の統合テストと、版の判定の単体テストで確かめる。
- 識別子（表と列の名前）に UTF-8 のバイトが入っている場合。

**スキーマの書き換えの前提の実機確認（B-127、2026-12-05。MySQL 8.0.46 と 8.4.13 で同じ結果）**

- `SHOW CREATE TABLE` の `latin1` の列の行は 3 つの形になる。(1) 句なし: 列に何も書かず引き継ぎ、表の照合順序が `latin1` の既定。(2) `COLLATE x` だけ: 列に何も書かず引き継ぎ、表の照合順序が既定でない。(3) `CHARACTER SET latin1 COLLATE x`: 列に文字セットを明示した（表の既定と同じでも出る）か、照合順序が表と違う。`ALTER TABLE ... ADD` で足した列も引き継ぐ。
- 試した型（`VARCHAR`、`CHAR`（`INVISIBLE` を含む）、`TINYTEXT`、`TEXT`、`MEDIUMTEXT`、`LONGTEXT`、`ENUM`、`SET`）では、句は型の直後に書かれ、`NOT NULL`、`DEFAULT`、`/*!80023 INVISIBLE */` はその後ろに来た。`ENUM` / `SET`（メンバーに `,`、`''`、`\\`、`)`、`CHARACTER SET latin1` を含む）の型の文字列は、`information_schema.COLUMNS.COLUMN_TYPE` と一致した。
- `information_schema.COLUMNS` の `CHARACTER_SET_NAME` と `COLLATION_NAME` は、引き継いだ列でも値が返った。
- **`latin1` の生成列が、`utf8mb4` に書き換えた列を参照すると、復元で値が静かに変わる。** `s` に UTF-8 の `あ` を入れた `latin1` の表の `g AS (concat(s,'!')) STORED` は、元は `E3818221`。`s` だけを `utf8mb4` にした表にファイルのヘッダー（非厳格の `sql_mode`）で `'あ'` を入れると、警告 1366 だけで `3F21` になった。`char_length(s)` の整数の生成列は 3 から 1 になった。`SHOW CREATE TABLE` の生成列の式には `_latin1'!'` の導入子が残る。
- **外部キーの片側の列だけを `utf8mb4` にすると、復元が `ERROR 3780` で止まる。** `FOREIGN_KEY_CHECKS=0` でも、親と子のどちらを先に作っても同じ。

### 14.9 `latin1` の列に入った UTF-8 以外の文字コード（B-105）

14.4 の分類で「不正」になる値の中には、`cp932`（Shift_JIS の Windows 版）や `EUC-JP` のバイト列を `latin1` の列に入れたものがある。`--latin1-as-utf8`（14.3）を文字コードの指定に広げられるかを、実機で確かめた。**案であり、コードは変えていない**。

確認日: 2026-11-23。`mysql:8.4`（8.4.13）。Go の変換は、リポジトリの外の使い捨てのモジュールで、`golang.org/x/text` v0.21.0 の `japanese.ShiftJIS` / `japanese.EUCJP` を使って確かめた（このリポジトリの `go.mod` には足していない）。5.7、5.6、MariaDB、8.0 では**確かめていない**（14.9.6）。

#### 14.9.1 `CAST(col AS BINARY)` で読み、Go で復号する

`latin1` の DB に、`s`（`VARCHAR`）、`c`（`CHAR`）、`x`（`TEXT`）の 3 列を持つ表を 2 つ作り、16 進リテラルで `cp932` と `EUC-JP` のバイト列を入れた（`EUC-JP` の表には、Python の `euc_jp` が符号化できない丸数字・IBM 拡張・`～` は入れていない。それらは 14.9.2 の全コードの照合で見る）。ダンプと同じ `SET NAMES utf8mb4` のセッションで `CAST(col AS BINARY)` を読み、Go で復号した。

| 文字列 | `cp932` のバイト列 | `EUC-JP` のバイト列 | Go の復号 |
| --- | --- | --- | --- |
| `日本語のテキスト` | `93FA967B8CEA82CC8365834C83588367` | `C6FCCBDCB8ECA4CEA5C6A5ADA5B9A5C8` | 両方とも一致 |
| `①②③㈱㌔`（機種依存文字） | `874087418742878A8760` | （入れていない） | 一致 |
| `髙﨑`（IBM 拡張） | `EEE0ED95` | （入れていない） | 一致 |
| `ﾃｽﾄ`（半角カナ） | `C3BDC4`（1 バイト） | `8EC38EBD8EC4`（`8E` + 1 バイト） | 両方とも一致 |
| `～`（波ダッシュ） | `8160` | （入れていない） | `U+FF5E`（全角チルダ）。`cp932` の列をサーバーが変換した結果と同じ |
| `ID:123 山田太郎`（ASCII との混在） | `49443A313233208E52936391BE9859` | `49443A31323320BBB3C5C4C2C0CFBA` | 両方とも一致 |

- `s`、`c`、`x` の 3 列とも同じ結果になった。**今の既定の読み（`CAST` なし）は、これらを二重エンコードの文字列にする**（`cp932` の `日本語のテキスト` は `“ú–{Œê‚ÌƒeƒLƒXƒg`）。14.2 の `latin1` の中の UTF-8 と同じ壊れ方である。
- 現在のバイナリでこの DB をダンプして、列を `latin1` のまま復元すると、11 行すべての 3 列がバイト単位で元と一致した（`HEX` で比較）。**列を `latin1` のまま MySQL に戻すだけなら壊れない**ことは、UTF-8 のときと同じである（14.2 の 1）。
- `x/text` の復号は、復号できないバイトでエラーを返さず `U+FFFD` に置き換える。さらに、`0x80` を `U+0080`（C1 制御文字）にする。**実装は、`U+FFFD` と `U+0080`〜`U+009F` が出たらエラーにしなければならない**（黙って落とさない）。

#### 14.9.2 サーバー自身の変換との全コードの照合

`x/text` の表が、サーバーの `cp932` / `ujis` の表と同じかを、全コードで比べた。全コードを `VARBINARY` に入れ、サーバーで `CONVERT(CONVERT(b USING cp932) USING utf8mb4)`（`ujis` も同様）を計算して、Go の復号と比べた。

| | 対象のコード数 | 同じ文字 | 違う文字 | サーバーだけ定義 | Go だけ定義 | どちらも未定義 |
| --- | --- | --- | --- | --- | --- | --- |
| `cp932` / `japanese.ShiftJIS` | 11,468（1 バイトの 0x80〜0xFF、2 バイトの全部） | 7,787 | **0** | 1,880 | 0 | 1,801 |
| `ujis` / `japanese.EUCJP` | 17,863（1 バイト、2 バイト、`8E` + 1 バイト、`8F` + 2 バイト） | 13,001 | 382 | 1,506 | 83 | 2,891 |

- **`cp932` は、Go が定義するすべてのコードで、サーバーと同じ文字になった**（違いは 0）。サーバーだけが定義しているのは、`F040`〜`F9FC` のユーザー定義領域（外字）の 1,880 コードで、サーバーはこれを私用領域（`U+E000` 以降）に変換する。**Go は未定義なので、実装ではエラーになる**（外字を黙って落とさない）。
- `cp932` の 398 コード（NEC の 13 区の `≒`、`≡`、`∫` など、NEC 選定の IBM 拡張 `ED40`〜`EEFC`）は、別のコードと同じ文字を指す。復号は同じ文字になるが、**文字として書いて `cp932` の列へ戻すと、元と別のコードになる**（サーバーで `8790`、`ED40` を `CONVERT(CONVERT(c USING utf8mb4) USING cp932)` で往復させると元に戻らない）。`utf8mb4` へ移す前提（14.5）では、問題にならない。
- **`EUC-JP` は表が違う**。違う 382 コードの内訳:
  - JIS と Microsoft の対応の違い 7 コード（`A1C0`、`A1C1`、`A1C2`、`A1DD`、`A1F1`、`A1F2`、`A2CC`）。サーバー（`ujis`）は JIS の対応で、`\`（`U+005C`）、`〜`（`U+301C`）、`‖`、`−`、`¢`、`£`、`¬` にする。Go は Microsoft の対応（`cp932` と同じ流儀）で、`＼`（`U+FF3C`）、`～`（`U+FF5E`）、`∥`、`－`、`￠`、`￡`、`￢` にする。`8FA2B7` も同じ種類（`~` と `～`）。
  - `F5`〜`FE` 行（ベンダー拡張とユーザー定義の領域）の 374 コード。サーバーは私用領域（`U+E000` 以降）に、Go は IBM 拡張の漢字などにする。
  - サーバーだけ定義の 1,506 コードは、同じ `F5`〜`FE` 行（2 バイトと `8F` + 2 バイト）の私用領域。Go だけ定義の 83 コードは、NEC の 13 区（丸数字など）で、サーバーの `ujis` は `?`（警告なし）にする。
- どちらが正しいかではなく、**表が違う**ということである。ダンプは `utf8mb4` の文字として書くので、復元後の文字は Go の表で決まる。`cp932` の列と `EUC-JP` の列に同じ `～` が来たとき、Go の表なら同じ `U+FF5E` になる。`ujis` の列へ戻す用途は、14.5 の書き換え（`utf8mb4` への付け替え）の対象外なので扱わない。

#### 14.9.3 サーバー側で変換する読み方は、値の読みに使えない

`CONVERT(CAST(col AS BINARY) USING cp932)`（`ujis` も同様）は、サーバーが `cp932` として解釈して、セッションの `utf8mb4` で返す。14.9.1 のサンプルでは、Go の復号と同じ文字が返った。ただし:

- 不正なバイト列（`0x80`、単独の `0x81`、`ujis` の単独の `A1`）は、**エラーにならず `NULL`**（警告 1300 `Invalid cp932 character string`）になる。元の `NULL` と区別できない（14.2 の `CONVERT ... USING utf8mb4` と同じ）。
- `ujis` で未定義の NEC 13 区は、**警告なしで `?`** になる。実在の `?` と区別できない。
- `cp932` の外字（`F040`）は、私用領域の文字（`U+E000`）になり、画面では空白に見える。

したがって**値の読みには使わず、`CAST(col AS BINARY)` で生のバイトを読んで Go で復号する**（14.2 の 2 と同じ結論）。サーバー側の `CONVERT` は、検出の集計（14.4 の `IS NULL` を数える方法）には使える。

#### 14.9.4 指定の形（`SPEC` の拡張）

**【案。実装は B-260 に積んだ】指定に文字コードを付ける。** 14.3 の `--latin1-as-utf8 SPEC` を、`--latin1-as SPEC=ENC` に一般化する。`ENC` は `utf8`、`cp932`、`eucjp`。`--latin1-as-utf8 SPEC` は `--latin1-as SPEC=utf8` の別名として残す（B-081 の案を変えない）。

- `SPEC` の形（`DB.TABLE.COLUMN`、各部分に `*`、繰り返し可）と、一致なし・`latin1` 以外の列へのエラーは、14.3 と同じ。同じ列に別の `ENC` が重なって指定されたら、エラーにする。`ENC` は最後の `=` で分ける。表や列の名前に `.` や `=` が入るときの指定の形は、14.3 と同じく**未決**（実装の項目で決める）。
- 読みは `CAST(col AS BINARY)` と、`ENC` に応じた Go の復号。復号できない値は、表、列、行のキーを示してエラーにする。`U+FFFD` と `U+0080`〜`U+009F` が出た場合に加えて、`cp932` の外字（14.9.2）もエラーにする。値ごとに「だめならそのまま」とはしない（14.3）。
- スキーマ（`--target mysql`）は、14.5 の対応表で `utf8mb4` に書き換える。`DEFAULT`、`COMMENT`、`ENUM` / `SET` の非 ASCII は、14.3 と同じく最初の実装ではエラーにする。`--target sqlite` / `postgres` は値だけが UTF-8 のテキストになる。
- 長さの上限は 14.5 と同じ。`cp932` と `EUC-JP` の全角文字は 2 バイトで 1 文字なので、`VARCHAR(n)`（`latin1` の n バイト）に収まる値は、`utf8mb4` の n 文字にも収まる（文字数は元のバイト数以下になる）。上限のエラーは起きにくいが、`VARCHAR(20000)` のようなサイズの上限は 14.5 のとおり変わらない。
- `EUC-JP` の表（14.9.2）は、`x/text` のものをそのまま使う案を推す。サーバーの `ujis` の表に合わせるには、382 コードの表を持つ必要がある。`cp932` の列と同じ文字になる利点があるので、その差は README に書く。
- 差分の局所性と決定性は 14.6 と同じ（値の文字は、その行のバイト列だけで決まる）。

**【却下】`--latin1-as-utf8` の `SPEC` で文字コードを自動で選ぶ。** 14.9.5 のとおり、短い値では決められず、データを足すだけで選ばれる文字コードが変わりうる（14.3 の `auto` の却下と同じ理由）。

#### 14.9.5 検出の限界（UTF-8 との見分け）

文字コードをバイト列の形だけで見分けられるかを、乱数で作った文字列で測った（各 100,000 件、シード固定）。文字は「自然な文章」を想定して、ひらがな・カタカナ 50%、JIS 第一・第二水準の漢字 40%、記号 5%、数字 5% の比で選んだ（漢字のみの場合は下に書く）。

| 文字数 | `cp932` のバイト列が UTF-8 として有効 | `EUC-JP` のバイト列が UTF-8 として有効 | UTF-8 のバイト列が `cp932` として復号できる | UTF-8 のバイト列が `EUC-JP` として復号できる | `cp932` のバイト列が `EUC-JP` として復号できる | `EUC-JP` のバイト列が `cp932` として復号できる |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | 5.15% | 11.10% | 50.06% | 5.45% | 11.42% | 71.56% |
| 2 | 1.55% | 1.41% | 51.91% | 0.87% | 1.25% | 59.43% |
| 3 | 0.37% | 0.23% | 41.52% | 0.09% | 0.16% | 49.61% |
| 5 | 0.02% | 0.02% | 30.56% | 0.00% | 0.00% | 34.92% |
| 10 | 0.00% | 0.00% | 13.64% | 0.00% | 0.00% | 13.96% |
| 20 | 0.00% | 0.00% | 2.65% | 0.00% | 0.00% | 2.31% |

漢字のみの場合も同じ傾向だった（1 文字の `EUC-JP` は 14.69% が UTF-8 として有効。`cp932` の 1 文字は 0%。10 文字で `EUC-JP` のバイト列を `cp932` として復号できる率は 5.52%）。

読み取れること:

- **「UTF-8 として有効」は、強い証拠になる方向と弱い方向がある**。`cp932` や `EUC-JP` のバイト列が偶然 UTF-8 として有効になる率は、3 文字で 0.5% 未満、5 文字で 0.03% 以下になる（漢字のみの場合を含む）。したがって、列の全部の値が UTF-8 として有効なら、UTF-8 である可能性が高い（14.4 の分類のとおり。1〜2 文字の値だけの列は別）。
- **逆に、「`cp932` として復号できた」は証拠にならない**。UTF-8 のバイト列は、1〜2 文字の約半数、10 文字でも約 14%、20 文字でも約 3% が、`cp932` として復号できてしまう（意味のない漢字や半角カナになる）。`EUC-JP` のバイト列も、`cp932` として復号できることが多い（1 文字で 72%、10 文字で 14%）。
- `EUC-JP` として復号できる率は低い（UTF-8 や `cp932` のバイト列は、5 文字以上でほぼ 0%）。なので、「`EUC-JP` として復号でき、UTF-8 としては不正で、`cp932` として復号できない」という絞り込みは効くが、短い値だけの列では決められない。
- 列には多くの行があるので、全行が同じ文字コードで復号できるかを見る列単位の検査は、値単位より強い。ただし値が短い列（コード、略称など）では、複数の文字コードで全行が復号できてしまう。

14.4 の `check` の C12 の「全部が不正」（info）の文言は、「`cp932` または `EUC-JP` の可能性」と拡張できる。ただし**判定でなく候補として挙げる**。列の全行が復号できた文字コードだけを挙げ、複数あれば全部を挙げて、「`--latin1-as SPEC=ENC` で試せる」とだけ書く。ダンプは自動では切り替えない（14.3）。

#### 14.9.6 確認していないこと

- 5.7、5.6、MariaDB、8.0 での `cp932` / `ujis` の変換表と挙動（14.9.2、14.9.3 の結果。8.4 と同じと推測しているだけで、「Tested」にしてはならない）。
- 14.9.5 の率は、乱数で作った文字列での測定である。実データ（実際の文章、コード、人名など）での率は測っていない。
- `sjis`（MySQL の `sjis` の表は `cp932` と違う）、`gbk`、`big5`、`euckr`、ISO-2022-JP など、日本語以外や別の符号化の列に入ったバイト列。
- `x/text` の別のバージョンでの表の違い。実装では `go.mod` の直接の依存に足すことになる（今は間接の依存として v0.21.0）。
- 読み出しの速度への影響（Go での復号の費用）。

## 15. ダンプの差分の要約の設計案（B-083）

この節は**案**であり、コードは変えていない。ダンプの終わりに「3 ファイルが変更、`orders` に +120 / −5 行、`users` は変更なし」のような、**前回の出力との差の要約**を出す機能の形を決める。git には依存しない（出力ディレクトリが git 管理でなくても動く）。

確定した方針（B-083 の仕様確定でユーザーが選んだ）: 既定では出さず `--summary` を付けたときだけ出す。人が読む形は標準出力、ログは今までどおり標準エラー出力。機械が読める形は `--summary-format json`。

### 15.1 位置づけと、前提にする不変条件

- 出力は 1 レコード 1 行で、`INSERT` の区切りは行の内容で決まる（4.2、`--rows-per-file` も同じ）。そのため、前回の出力と今回の出力は**行の単位で比べられる**。これがこの機能の前提であり、新しい出力形式は要らない。
- 要約は**出力ファイルの内容を変えない**。要約を出すかどうかで、全ファイルがバイト単位で同じになる（決定性）。要約は標準出力にだけ出す。
- 要約は**行の値を含まない**。含むのは、DB 名、表名、ファイル名、件数だけ（個人情報がログや標準出力に出ない。README の Security の節と矛盾しない）。
- 比べる相手は、**今回の実行が書き換える前の、出力ディレクトリの同じ名前のファイル**である。前回のダンプが git の履歴にあるかどうかは見ない。

### 15.2 要約の内容

**単位**: 要約は次の「単位」ごとに 1 件を出す。ファイルではなく論理的な単位にするのは、`--rows-per-file` でファイルが増減したとき、部品のファイル名が変わるだけで行は同じ、という場合に行の増減が出ないようにするためである（4.1 の【実装】のとおり、テーブルが 1 ファイルから複数ファイルに増えると名前が変わる）。

| 単位 | 含まれるファイル | 数えるもの |
| --- | --- | --- |
| `schema` | `<db>.00-schema.sql` | 行（`+n / −m 行`） |
| `data` | `<db>.10-data.<table>.sql`、または `<db>.10-data.<table>.0001.sql`, `.0002.sql`, ... の全部（部品の番号順につないで 1 つの流れとして比べる） | 行（レコード。`+n / −m 行`） |
| `triggers` | `<db>.20-triggers.sql` | 行 |
| `constraints` | `<db>.90-constraints.sql` | 行 |

部品のファイル名からテーブル名を取り出すには、`naming` に、`DataFileParts` の逆を行う関数を足す。エスケープ後のテーブル名には `.` が入らない（`naming` の規則）ので、`<db>.10-data.` の後ろの最初の `.` までがテーブル名、その後ろの 4 桁以上の数字が部品の番号、と曖昧さなく分けられる。

**状態**（単位ごと）:

| 状態 | 意味 |
| --- | --- |
| `added` | 前回のディレクトリになく、今回書く（新しい DB、新しいテーブル） |
| `removed` | 前回あり、今回は書かない（テーブルを落とした。実行が消す古いファイル。`removeStale` と同じ集合） |
| `changed` | 両方にあり、内容（バイト列）が違う |
| `unchanged` | 両方にあり、全ファイルがバイト単位で同じ |

- **`removed` の集合は `removeStale` が消す集合と一致させる**（同じ `ownedEntries` で数える）。出力ディレクトリにある、このツールが管理しない名前のファイルは、数えない（今のダンプも触らない）。要約に出たファイルと、実際に書き換わったり消えたりしたファイルが一致することを、テストの条件にする（15.7 の実装の分け方に書く）。
- **行の数え方**: 更新された行は、**1 行の削除と 1 行の追加**になる（`+1 / −1`）。要約が見るのはテキストで、前回のファイルの行から主キーを取り出すこと（SQL のリテラルを解析すること）はしない。主キーで対応づけて「更新」を数える案は、行の解析が要り、値の表現（4.2、5 節）に依存するので採らない。
- **行の同一性は、行末の `,` と `;` を除いて決める**。`INSERT` の区切りは行の内容で決まる（4.2）が、行が増減すると、その近くの行の末尾が `,` から `;` に、またはその逆に変わる（行が文の最後かどうか）。末尾を含めて比べると、中身が同じ行が「1 行消えて 1 行増えた」と数えられる。次の模擬の実験で確かめた（確認日: 2026-11-12。Python の模擬で、5000 行のテーブルに 1 行の削除、1 行の挿入、1 行の更新をした。区切りは行のハッシュで決めた）: 末尾を含めて比べると +2 / −3、末尾を除くと本来の +2 / −2 になった。この模擬は本ツールの `datafile.Stream` そのものではなく、実装の項目では本物の出力で確かめる。
- **データでない行**（ファイルの固定ヘッダー、`INSERT INTO ... VALUES` の行、ファイルの終わりの行）は、行の数に入れない。固定なので変わらないが、`--rows-per-file` や区切りの変化でこれらの行は増減する。行の数は、**行の本体が `(` で始まる行**だけを数える。
- **`schema` / `triggers` / `constraints`** は、行の区切りの規則がない（`;` が本体に入る。トリガーは 4.2 の対象外）ので、**行をそのまま**（末尾を除かずに）比べて、`+n / −m 行` を出す。
- **変更なし**: 人が読む表では、変更のない単位は**一覧に出さず、合計の行に件数だけ**入れる（巨大なディレクトリで、変更のない数千のテーブルが表を埋めないため）。JSON では、**変更のない単位も 1 行ずつ出す**（機械が、全部を決まった形で受け取れる。絞り込みは受け取り側）。
- **出力ディレクトリが空、または存在しない**（初回）: 全部が `added`。`added` の行数は、今回書いた行を数える。`removed` の行数は、前回のファイルを読んで数える。
- **複数 DB**: `--jobs` や DB の指定順によらず、結果は DB 名、単位の種類（`schema`、`data` の表名順、`triggers`、`constraints`）の順に並べる。この順は、出力ファイル名の辞書順と同じである。

### 15.3 出力の形

**人が読む表**（`--summary`。既定の形式）。標準出力に出す。例:

```
summary: 3 changed, 1 added, 0 removed, 41 unchanged (files: 5 changed, 2 added, 0 removed)
  changed  shop.schema              +2 -1 lines
  changed  shop.data.orders         +120 -5 rows  (2 -> 3 files)
  added    shop.data.coupons        +300 rows
```

- 先頭の 1 行が合計（単位の数と、ファイルの数）。単位ごとの行は、変更のあるものだけ。
- 変更のない実行では、先頭の 1 行だけ（`summary: 0 changed, 0 added, 0 removed, 44 unchanged (files: ...)`）。何も出ないのではなく、**要約を頼んだら必ず合計の行が出る**（出なかったことと、変更がなかったことを区別するため）。
- `(2 -> 3 files)` は、`--rows-per-file` で部品の数が変わったときだけ付ける。

**機械が読める形**（`--summary-format json`）。JSON Lines。単位ごとに 1 行、最後に合計の 1 行:

```
{"kind":"unit","db":"shop","unit":"data","table":"orders","status":"changed","added":120,"removed":5,"unit_of":"rows","files_before":2,"files_after":3,"exact":true}
{"kind":"total","units":{"changed":3,"added":1,"removed":0,"unchanged":41},"files":{"changed":5,"added":2,"removed":0,"unchanged":..},"added":420,"removed":6,"exact":true}
```

- `table` は `data` のときだけ。`unit_of` は `rows`（`data`）か `lines`（それ以外）。
- 時刻や所要時間を入れない（15.1。決定性）。

**`--summary-format`**: `table`（既定）か `json`。`--summary` なしで `--summary-format` だけを渡したら、使い方のエラーにする（黙って無視しない）。値が `table` と `json` 以外でも使い方のエラー。

**標準出力と終了コード**: 要約は標準出力にだけ出す（ログは標準エラー出力。README の「エラーと警告は標準エラー出力」と、13.5 の `check` の流儀と同じ）。`--summary` がなければ、標準出力には今までどおり何も出ない。終了コードは変えない（0 と 1。差があっても 0）。`git diff --exit-code` のような「差があれば 1」は、この案に入れない（`--summary-format json` を読めば足りる。要るなら別の項目にする）。

### 15.4 比べる相手の読み方と、大きなテーブルで時間とメモリを増やさない方法

**いつ比べるか**: 全 DB を一時ファイルに書き終えた後、**commit の前**に比べる。commit の後は前回のファイルが残らない（置き換わる）ので、比べるなら commit より前しかない。前回のファイルは commit まで手つかずで残る（README の「Failure handling」）ので、新しい一時ファイルと、前回の最終のパスのファイルを、**読み取りだけで**比べられる。

**読み方**: 2 つのファイルを、1 行ずつ**ストリームで**読む（一度に全体を読み込まない）。行の長さは、`BLOB` の 16 進で数 MB になりうるので、行を保持せず、**行ごとにハッシュ（FNV-1a の 64 ビット）と長さだけ**を取って比べる。`data` の単位は、前回の部品を番号順に、今回の部品を番号順に、それぞれ 1 本の流れにつないで読む。

**比べ方（順序が同じことを使う）**: 前回と今回の行は、同じ順序（4.2 と 5 の並び順）で並んでいる。だから、2 本の流れを**先頭から同時に進め**、一致する間は進め、食い違ったら、**前方の限られた窓の中**で、次に一致する行を探す（行の追加は今回の側だけ、削除は前回の側だけが進む）。窓の中のハッシュだけを持つので、**メモリは窓の大きさで決まり、テーブルの大きさによらない**。

- **窓の大きさ**: 既定は 65,536 行（行あたり 16 バイトのハッシュと長さで 1 MiB 程度）。変更が散らばっていても、食い違いは小さな範囲にとどまるので、窓は足りる。
- **窓を超える食い違い**（連続して数十万行を入れ替えた、並び順の規則が変わった、など）: 窓を、**上限（既定 100 万行。16 MiB 程度）まで倍にして**探し直す。上限でも見つからなければ、そこで探すのをやめ、そこまでを「全部が削除と追加」として数えて、**`exact: false`** を付ける（人が読む表では、数の前に `>=` を付ける）。**黙って近似にしない**。厳密な数が要る場合の方式（ハッシュで分けた一時ファイルを使う外部の突き合わせ）は、この案の範囲外とし、必要になってから足す（その一時ファイルは `.mysqldance-NNNN.tmp` の名前にして、`sweepTemps` が掃除できるようにする）。
- **ハッシュの衝突**: 64 ビットなので、位置まで同じ別の行が一致と判定される確率は無視できる。ただし要約は参考の情報で、復元の正しさには関わらない（出力ファイルそのものは変えない）。
- **速い道**: 前回と今回で、サイズが同じで、バイト列が同じ（先頭から比べて最後まで一致）なら、`unchanged` として行の突き合わせを省く。変更のないテーブルは、前回のファイルを 1 回読むだけで済む。

**時間**: 比べるのは、前回のファイルを 1 回、今回の一時ファイルを 1 回、順に読む費用である。ダンプ自体はテーブルを `SELECT` して書くので、その費用に比べると小さい（読み出しの待ちがなく、ページキャッシュに今回のファイルが残っていることが多い）。ただし**`--summary` を付けない実行に費用を乗せない**（15.5 の既定が `--summary` を求める理由の 1 つ）。実測は、実装の項目で、大きなテーブル（数千万行）で行う（この案では確かめていない。15.8）。

**並列度**: テーブルごとの比べ方は独立なので、`--jobs` のワーカーで並べられるが、**最初の実装は直列にする**（比べる費用は読み出しより小さい。効くと分かってから並べる）。

**圧縮されたファイル（B-263）**: `.gz` のファイルは、`internal/dumpread` と同じく gzip で展開して比べる。展開した内容で比べるのは、圧縮したバイト列が Go の版で変わる（19.4）ためである。ファイル名から `.gz` を外して単位にまとめ、`.gz` のファイルと非圧縮の同じ名前のファイルを同じ単位にする。そのため `--compress gzip --summary` の表ごとの件数は非圧縮の場合と同じで、`--compress` をどちら向きに切り替えた直後も、前回のファイルと今回のファイルが同じ単位になり、展開した内容で件数を比べる。単位のキーは、DB 部と表部をそれぞれエスケープ済みの名前全体の SHA-256 の先頭 16 桁に揃える（B-297）。`naming` の短縮形は切り詰め長に関係なくその値を `~` の後ろに付けるので、短縮していない形はその部分から計算する（`~` は短縮していない名前に現れない）。これにより、`.gz` の 3 バイトや分割番号の長さでファイル名の短縮が変わっても前回と今回が同じ単位になり、前回側に短縮形と非短縮形の両方があるときも 1 つの単位にまとめてすべてのファイルを決まった順で読む。表示する表名は今回の綴り、今回に無ければ前回の綴りにする。別の表の名前（先頭が同じでハッシュが違うものを含む）と、case-safe のエスケープの違いは別々の単位のままである。展開できない `.gz` は、ダンプも比較も失敗させず、そのファイルを単位から外して `unparsed`（`unread`、`exact` は false、件数は 0）として報告する。

**複数ファイル**: 前回のディレクトリの読み取りは、書き込み側と同じ出力ディレクトリを対象にする。出力ディレクトリが読めない（権限）、前回のファイルが読めない場合は 15.6 のとおり。

### 15.5 フラグの名前と既定

| フラグ | 既定 | 意味 |
| --- | --- | --- |
| `--summary` | 出さない | 前回の出力との差の要約を、commit の後に標準出力へ出す |
| `--summary-format table\|json` | `table` | 要約の形式（`--summary` と一緒に使う） |

- **既定は出さない**（確定した方針）。理由: (1) 比べるには前回のファイルを全部読むので、全ダンプの費用が増える。(2) 標準出力は今は何も出さない。既存のスクリプトが標準出力を前提にしていないとは限らず、既定で出すと**既存の利用者の出力が変わる**。(3) 出力の形式を変える変更は README を更新する不変条件があるが、既定が変わらなければ出力ファイルの形式は変わらない。
- **B-091（完了時の要約を `Info` で出す）とは別のもの**。B-091 は今回の実行の件数（DB、テーブル、行、ファイル数、所要時間）をログに 1 行出す。B-083 は前回との差を標準出力に出す。件数の集計は共有できるが、依存はしない（B-091 は B-053 の後）。
- **B-084（git との連携）とは依存しない**。要約は、将来の `--commit` のコミットメッセージの材料になりうるが、この案では扱わない（B-084 の項目に書いてある）。
- `--summary` は `check`（13 節）には付けない。`check` はファイルを書かない。

### 15.6 失敗時のファイルの扱い（README の「Failure handling」との整合）

結論: **矛盾しない**。次の 4 つを守る。

1. **比較は commit の前に、読み取りだけで行う**。前回のファイルにも今回の一時ファイルにも書き込まない。前回のダンプが残ることは、比較の有無で変わらない。
2. **比較に失敗したら、commit の前の失敗として扱う**。前回のファイルが読めない、読んでいる途中で I/O エラーが出た、Ctrl-C が来た、などは、「commit の前の失敗」（README の 2 つ目）と同じ扱いにする: 最終のパスは何も変わらず、一時ファイルは消え、終了コードは 1。`--summary` は明示して頼まれたものなので、**比較できなかったのに黙ってダンプだけ成功させない**（要約が出なかったことに気づけない）。`--summary` なしの実行は、比較をしないので、この失敗が起きない。
3. **要約は commit が成功してから出す**。比較は commit の前に済ませて結果を持っておき、標準出力に出すのは、commit と古いファイルの削除が終わった後にする。commit が途中で失敗した（新旧が混ざりうる）場合は、要約を出さず、今までどおりエラーにする。「要約が出た」ことが「出力ディレクトリが新しい状態になった」ことの印になる。
4. **比較は新しい一時ファイルを作らない**（15.4 の厳密な数のための外部の突き合わせを足すときは、`sweepTemps` の対象の名前にする）。ディスクの余裕の要件（README の「古いファイルと新しいファイルの両方の分」）は変わらない。

標準出力が閉じていて書けない（パイプの相手が死んだ）場合: 出力ディレクトリはすでに新しい状態になっているので、**ダンプの失敗にはしない**。ただし要約が出せなかったことは、標準エラー出力にエラーとして出し、終了コードは 1 にする（黙って落とさない。出力ファイルは変わっていないことをメッセージに書く）。

killed（`SIGKILL`、電源断）: 比較は一時ファイルしか作らず、commit の前なので、今の「Killed processes」の説明がそのまま当てはまる。

### 15.7 実装の分け方（案）と、別件

実装は、この案を見てから別項目にする（この項目では積まない）。分け方の案:

1. **行の比較の部品**（`internal/summary` のような新しいパッケージ。DB に触れない純粋な関数）: 2 本の行の流れを比べて、追加と削除の数、`exact` を返す。行末の `,` / `;` の正規化、窓の拡張、上限を超えたときの `exact: false`、長い行（数 MB）、空の流れ、片方だけの流れを、テストで押さえる。ここに 15.2 の模擬の再現（本物の `datafile.Stream` の出力を使う）を入れる。
2. **単位への分け方**: `naming` に部品のファイル名からテーブル名と番号を取り出す関数を足し、前回のディレクトリのファイルを単位に振り分ける。`removeStale` と同じ `ownedEntries` を使い、「要約に出たファイル = commit が変えるファイル」をテストする。
3. **`dump.Run` への組み込み**: 書き終えた後、commit の前に比べる。結果は `Options` のコールバックか、`Run` の戻り値の構造体で返す（`Run` の呼び出し側の互換のため、コールバックが穏当。実装の項目で決める）。
4. **CLI と README**: `--summary` / `--summary-format`、表と JSON の出力、README の「Failure handling」と使い方の節。標準出力に何かを出す最初の機能なので、`--version` 以外で標準出力が空でなくなることを README に書く。

別件: この調査で、コードの変更が要る別件は見つかっていない。

### 15.8 確認していないこと

- 巨大なテーブル（数千万行）での比べる時間とメモリの実測。窓の既定（65,536 行）と上限（100 万行）は、模擬と見積もりであって、実測ではない。
- `--target sqlite` / `--target postgres` の出力での、行の同一性（末尾の除き方）。両方とも `datafile.Stream` で `INSERT` の区切りを決めるが、行の形（`(...)` で始まるか）は、実装の項目で本物の出力で確かめる。
- 実行の途中で出力ディレクトリのファイルが他のプロセスに書き換えられた場合の要約（README は同じディレクトリへの同時実行を禁じている）。
- 位置が動かない更新（主キーの値が変わる更新）を「更新」として数える案（15.2 で採らなかった）。
- ファイル名の衝突や長さの制限（B-096 から B-103）で名前を短縮した後の、部品のファイル名の解析。名前の規則が変わったら、15.2 の「部品のファイル名からテーブル名を取り出す」を見直す。

## 16. ファイル形式（CSV / JSON Lines / Parquet）の出力の設計案（B-075）

この節は**案**であり、コードは変えていない。11 節（調査の記録）ではなく、設計の案として書く。ClickHouse・DuckDB・StarRocks・Doris のような OLAP の DBMS は、`INSERT` の SQL より、CSV・JSON Lines・Parquet のほうが速く自然に取り込める。この節は、本ツールの不変条件（決定性、差分の局所性、黙って落とさない）を、これらの形式でも守れるかを、実機で確かめた結果と、出力の形の案としてまとめる。**実装するかどうかは決めない**。優先順位（16.6）は案である。

実験の環境（確認日: 2026-11-16）: Python 3.13.5、`pyarrow` 26.0.1、`duckdb` 2.0.0、`uv` 0.13.8（`uv run --with pyarrow --with duckdb python3 -I <script>`）、linux/aarch64。MySQL には接続していない。**値は、MySQL の型の端（`DECIMAL(65,30)`、`BIGINT UNSIGNED` の最大、`DATETIME(6)` の 1000-01-01 と 9999-12-31 23:59:59.999999、`BIT(64)`、`TIME` の ±838 時間、空文字と `NULL`、空のバイト列、改行と `NUL` を含む文字列）を Python で作って書き、`pyarrow` と `duckdb` で読み戻した**。本ツールの `internal/` の実装は使っていない。

### 16.1 前提にする現状

- 今の出力は SQL だけ（`--target` が MySQL・SQLite・PostgreSQL の方言を選ぶ）。データは 1 レコード 1 行で、`INSERT` の区切りは行の内容で決まる（4.2）。1 行を変えると、`git diff` に出るのはその行の近くだけになる。
- MySQL の公式イメージの `docker-entrypoint-initdb.d` が実行するのは `*.sql`、`*.sh`、圧縮した SQL だけである（既知の動作。この節では再確認していない）。**CSV・JSON Lines・Parquet の出力は、MySQL への復元には使えない**。「他の DBMS への取り込み用」の出力になる。
- 5 節の値の表現（`BIT` は `b'10101'`、BLOB は `0x...`、`-0` は `-0e0` など）は、SQL のリテラルの話で、ファイル形式には持ち越せない。形式ごとに表現を決め直す必要がある（16.4）。

### 16.2 決定的な出力にする条件

同じデータを 2 回書いて、バイト単位で一致するかを確かめた（Parquet は、2 回の間に 1.1 秒空けて、作成時刻が入っていないかを見た）。

| 形式 | 条件 | 確かめた結果 |
| --- | --- | --- |
| CSV | 文字コードは UTF-8、改行は LF、引用の規則（どの値を `"` で囲むか）、`NULL` の表記、バイナリと日時の表記を固定する。**自前の書き出しなので、固定すれば決定的になる** | Python の `csv.writer`（`lineterminator="\n"`、`QUOTE_MINIMAL`）で 2 回書いて一致 |
| JSON Lines | キーの順を列の順に固定する。空白を入れない（`separators=(",",":")`）。非 ASCII を `\uXXXX` にするか UTF-8 のままにするかを固定する。数値の表記（`-0.0`、指数）を固定する | `json.dumps`（`sort_keys=True`）で 2 回書いて一致 |
| Parquet | 書き出しのライブラリと版、圧縮（`none` を勧める）、辞書エンコード（`use_dictionary=False`。辞書は値の出現順に依存する）、ページの版、行グループの区切り、メタデータ（`created_by`、`ARROW:schema`）を固定する | `pyarrow` 26.0.1 の既定のままでも、`duckdb` 2.0.0 の `COPY ... (FORMAT parquet, COMPRESSION uncompressed)` でも、1.1 秒空けた 2 回の出力は一致した。**作成時刻はファイルに入らない**。`created_by` は版の文字列（`parquet-cpp-arrow version 26.0.1`、`DuckDB version v2.0.0 (build ...)`）なので、**ライブラリを上げるとフッターが変わる**。`snappy`・`zstd`・`gzip` も、同じ版の同じ処理の中では一致した |

- Parquet の固定が要るのは**版をまたぐ決定性**で、ここは確かめていない（16.8）。ライブラリの版を上げたときにファイルが変わる可能性は残る。本ツールは Go なので、`pyarrow` ではなく Go のライブラリ（`apache/arrow-go` など）で書くことになる。**Go のライブラリでの決定性は未確認**。
- `pyarrow` の既定では、Arrow の型を `ARROW:schema` というメタデータにも入れる（`store_schema=False` で止められる）。この版では、小さな表で、既定が 2846 バイト、固定した設定（`compression="none"`、`use_dictionary=False`、`write_statistics=False`、`data_page_version="2.0"`、`store_schema=False`）が 1182 バイトだった。

### 16.3 Git で差分を見られるか

20,000 行（`id` と 約 50 バイトの文字列。1 行ごとに内容は異なる）の表を、1 行更新・1 行挿入（9000 行目の後）・1 行削除（14000 行目）したときを比べた。

| 形式 | `git diff` で読めるか | 1 行を変えたときの差分 |
| --- | --- | --- |
| CSV / JSON Lines | 読める（行ごと） | 更新・挿入・削除のどれも、差分は 2 行以内（更新は −1 / +1、挿入は +1、削除は −1）。**改行を含む値があると、CSV は 1 レコードが複数の物理行になる**（実験では 4 レコードが 6 行）。JSON Lines は `\n` にエスケープされるので 1 行のまま |
| Parquet | **読めない**（`Binary files differ`）。差分の「大きさ」は別に測る必要がある | 下記 |

Parquet は、行グループごとの列データのバイト列のハッシュを比べて、「元のファイルにない行グループが何個できたか」を数えた（元は 20 個の行グループ）。

| 行グループの区切り方 | 1 行更新 | 1 行挿入 | 1 行削除 |
| --- | --- | --- | --- |
| 1000 行ごとに固定（`row_group_size=1000`） | 1 | 12（21 個に増えて、挿入位置の後ろが全部変わる） | 6（削除位置の後ろが全部変わる） |
| `pyarrow` の `use_content_defined_chunking=True`（ページの区切りを内容で決める。行グループは固定のまま） | 1 | 12 | 6 |
| **行の内容で区切る**（4.2 と同じ FNV-1a + `mix32` の余りが 0 の行の後で、`ParquetWriter.write_table` を行グループごとに呼ぶ。平均 1000 行） | 1 | **1** | **1** |

- 結論: **Parquet でも、行グループの区切りを行の内容で決めれば、差分の局所性（1 行の変更で変わるのは 1 個の行グループ）を満たせる**。`pyarrow` の内蔵の content-defined chunking は、ページの中の分割であって、行グループの区切りには効かない（上の表の 2 行目）。区切りは自前で書く必要がある。
- 同じ 3 つの変更を、`git commit` と `git gc --aggressive` で pack にした増分は、**どの形式でも 1 KiB 前後**だった（固定の行グループも含む。`git` の delta がバイト列のずれを吸収する）。つまり、リポジトリの大きさだけを見れば、行グループの区切りの違いは出ない。**この実験は、非圧縮の Parquet だけで、圧縮したときの pack の増分と、`gc` の前（loose object）の大きさは確かめていない**。
- したがって、Parquet の問題は大きさではなく、**差分を人が読めないこと**である。本ツールが Git 管理を想定する理由（レビューで差分を読む）は、Parquet では満たせない。行グループを内容で区切るのは、「同じ行は同じバイト列になる」ことで、変更の検出や重複排除に効く、という位置づけになる。
- 圧縮したときの大きさ（20,000 行、非圧縮は約 1.12 MB）: `snappy` 約 0.82 MB、`gzip` 約 0.49 MB、`zstd` 約 0.41 MB。

### 16.4 値を欠落なく表せるか

形式の中で表せるかと、**読む側の標準的なツール（`duckdb` 2.0.0、`pyarrow` 26.0.1）が元の値で読めるか**を分けて書く。「読む側が変える」ものは、本ツールの不変条件（黙って落とさない）に関わる。

| 値 | CSV | JSON Lines | Parquet |
| --- | --- | --- | --- |
| `NULL` と空文字 | RFC 4180 に `NULL` はない。**区別できるのは、`\N` のような専用の表記を決めたときだけ**。`duckdb` の既定（`nullstr` なし）では、空のフィールドも `""` も `NULL` になり、区別できなかった。`nullstr='\N'` を渡すと区別できた。また、**文字列の値 `\N` が `NULL` と同じ表記になる**（実験で確認）ので、値の `\N` のエスケープ規則が要る | `null` と `""` で区別できる | 区別できる（`pyarrow`・`duckdb` とも読み戻しで一致。`NULL` の BLOB と空の BLOB も区別できた） |
| バイナリ（`BLOB`、`BINARY`） | 16 進の文字列にする。**文字列と同じ見た目で、型が分からない** | 同じ（16 進か base64 の文字列）。`duckdb` の `read_json_auto` は `VARCHAR` で読んだ（`BLOB` にならない） | `BYTE_ARRAY`（文字列の論理型なし）。`duckdb` は `BLOB` で読んだ |
| 不正な UTF-8 の文字列（`latin1` の列に入った UTF-8、14 節） | 書けるが、読む側が UTF-8 として扱うとエラーか置換になる | **JSON の文字列に入れられない**。16 進にする | `string` 型は不正な UTF-8 を拒否する（`pyarrow`）。`binary` 型にする |
| 改行・CRLF・`NUL` を含む文字列 | `"` で囲めば表せる（`duckdb` で読み戻して一致）。**ただし 1 レコードが複数行になる** | エスケープされる | 表せる |
| `DECIMAL(65,30)` | 文字列で全桁を保てる | **JSON の数値にすると、読む側が `double` にする**ので、文字列にする。`duckdb` は文字列のまま `VARCHAR` で読んだ | `pyarrow` の `decimal256(65,30)` で書けて、`pyarrow` で読み戻すと一致する。**`duckdb` 2.0.0 は `DECIMAL` の幅が 38 までで、65 桁の列を `DOUBLE` として読み、`1.5` が `1.4999999999999998` になった（エラーにならない）**。38 桁を超える列は、文字列にするほうが安全 |
| `BIGINT UNSIGNED`（最大 18446744073709551615） | そのまま書ける | JSON の数値としては書ける。`duckdb` は `HUGEINT` で読んで保てた。**JavaScript の `Number` は 2^53 を超えると丸める**（`node` が無く、この実験では確かめていない）ので、受け手によっては文字列にする必要がある | `UINT_64` で保てた（`duckdb` は `UBIGINT`） |
| `BIT(n)` | 整数かビット列の文字列。**幅 `n` が分からなくなる** | 同じ | `uint64` で保てた（`BIT(64)` の最大値も一致）。**幅は分からなくなる**。`duckdb` の `BIT` 型には自動ではならない |
| `DATETIME(6)` | `1000-01-01 00:00:00.000000` のような文字列で表せる。**ゼロ日付（`0000-00-00`）や `2024-00-00` も文字列としては書ける** | 同じ | `timestamp[us]`（`isAdjustedToUTC=false`）で、1000-01-01 と 9999-12-31 23:59:59.999999 は一致。**ゼロ日付は表せない**（`duckdb` も `'0000-00-00'` を `TIMESTAMP` にできず、変換のエラーになる） |
| `TIME`（±838:59:59） | 文字列で表せる | 同じ | `pyarrow` の `duration[us]` は論理型のない `INT64` で書かれ、`duckdb` は `BIGINT`（3020399000000）で読んだ。**単位が分からなくなる**。Parquet の `TIME` の論理型で 24 時間を超える値を表せるかは未確認 |
| `FLOAT` / `DOUBLE`（`-0`） | 文字列で表せる（`-0.0`）。`FLOAT` は最短表記に直す（5 節と同じ） | 同じ | `float` / `double` で `-0.0` を保った（`duckdb` で確認）。`FLOAT` は `float32` で書けるので、5 節の最短表記の問題がなくなる |
| `NaN` / `Infinity` | **MySQL の `FLOAT` / `DOUBLE` は格納できないので、起きない**。実験では、形式の限界を見るために作った | 標準の JSON に無く、`allow_nan=False` で書けない | 書ける |
| `JSON`、`ENUM`、`SET` | 文字列 | JSON の値としてではなく、文字列にする（元の空白を保つため） | `string` |

- **型の情報なしで読むと、型が変わる**: `duckdb` の `read_csv` を型の指定なしで使うと、`1e3` の列が `DOUBLE` になった（`'007'` の列は文字列のまま）。`read_json_auto` は、`BIT`・`BLOB`・`DATETIME` の文字列を、型の情報なしでは区別できない（日時は `TIMESTAMP` に推論された）。**CSV と JSON Lines は、型の情報を別に渡さなければ、読む側ごとに値の解釈が分かれる**。
- **表せないものの一覧**: Parquet のゼロ日付、Parquet の `TIME` の範囲（未確認）、JSON Lines の不正な UTF-8（16 進にする）、CSV の `NULL`（専用の表記が要る）。表せるが、読む側が値を変えるもの: `duckdb` の Parquet の `DECIMAL` 38 桁超（`DOUBLE` になる）、JavaScript の 2^53 超（未確認）。

### 16.5 型の情報（スキーマ）の置き場所の案

SQL の出力は、`<db>.00-schema.sql` に DDL を置く（4.1）。ファイル形式の出力で型を残す場所は、形式ごとに違う。

- **CSV と JSON Lines**: データのファイルに型が無いので、**別のファイル**に置く。案: `<db>.00-schema.json`（DB 全体で 1 つ。テーブルごとに、列の順、列名、MySQL の型の文字列（`SHOW CREATE TABLE` の列の定義）、NULL 可否、文字コード、バイナリ・日時・`BIT` の表記の規則を、キーの順を固定した JSON で書く）。MySQL の DDL（`SHOW CREATE TABLE` の結果）をそのまま置く案もあるが、**読む側が MySQL の DDL を解析しなければならない**ので、JSON のほうが機械に向く。`<db>.00-schema.sql`（`--target mysql` の DDL）を**併せて出す**ことで、MySQL 以外の復元先でも、人が DDL を読んで列の型を決められる。
- **Parquet**: ファイルに型（論理型）が入るので、`pyarrow` や `duckdb` は型を引き継ぐ。ただし、**MySQL の元の型（`BIT(n)` の幅、`TIME` の範囲、`ENUM` の値の一覧、`unsigned` か）は Parquet の型だけでは分からない**。案: Parquet の key-value メタデータに、列ごとの MySQL の型の文字列を、キー順を固定して入れる（これも決定的にできるはずだが、**メタデータを入れたときの決定性は未確認**）。または、CSV と同じ `<db>.00-schema.json` を併せて出す。**後者のほうが、形式によらず同じ仕組みで済む**。
- **38 桁を超える `DECIMAL`**（16.4）は、Parquet でも**文字列の列**にして、型の情報（`schema.json`）に「元は `DECIMAL(65,30)`」と書く案。読む側が黙って `DOUBLE` にするのを避けるため。

### 16.6 実装する形式の優先順位と、CLI の案

優先順位（案。**実装を決めるものではない**）:

1. **JSON Lines**: 本ツールの不変条件のうち、**差分の局所性と、Git での差分の読みやすさを、そのまま満たせる**唯一の形式（16.3）。`NULL` と空文字、改行、`DECIMAL`（文字列）も落とさずに表せる（16.4）。決定性は自前の書き出しで決まり、**依存を足さずに Go の標準ライブラリだけで書ける**。型は `schema.json` で渡す。ClickHouse（`JSONEachRow`）や DuckDB（`read_json`）が読める。
2. **Parquet**: 型を持ち、OLAP の DBMS が列指向のまま速く取り込める。**行グループを内容で区切れば、差分の局所性も満たせる**（16.3）が、Git の差分は読めず、**Go のライブラリの追加と、そのライブラリでの決定性の確認が要る**（未確認）。`DECIMAL` 38 桁超とゼロ日付の扱いを決める必要がある。取り込み用であり、Git 管理の主役ではない。
3. **CSV**: 一番広く読まれるが、`NULL` の表記が DBMS ごとに違い（16.4）、型が無く、改行を含む値で行が分かれる。書き出しは簡単だが、**復元側の設定（`nullstr`、引用、型）を利用者に任せる部分が大きい**。他の 2 つで足りない場合の、最後の選択肢とする。

CLI の案:

- **形式と方言は別の軸にする**: 今の `--target`（`mysql` / `sqlite` / `postgres`）は SQL の方言を選ぶ。ファイル形式は SQL の方言ではないので、`--target` に `jsonl` や `parquet` を足さず、**別のフラグ（例: `--format sql|jsonl|parquet|csv`。既定 `sql`）**にする案。`--format` が `sql` 以外のときは、`--target` を併せて渡したら使い方のエラーにする（黙って無視しない）。型の名前は `schema.json` に MySQL の型で書くので、方言に依存しない。
- **ファイル名**: データは `<db>.10-data.<table>.jsonl`（`.parquet`、`.csv`）とし、`--rows-per-file`（4.1）の規則（`.0001` の番号）も同じにする。`schema.json` は `<db>.00-schema.json`。辞書順の規則は変えない。
- **B-155（`--target duckdb`）と B-156（`--target clickhouse`）への影響**: Parquet か JSON Lines を出せれば、DuckDB と ClickHouse は SQL の方言の writer を足さなくても、取り込める（B-072 の DuckDB で `bytea` が黙って別のバイト列になった問題と、B-073 の ClickHouse が範囲外の整数を黙って別の値にする問題を、**取り込みの経路から外せる**）。ただし、`DECIMAL` 38 桁超（16.4）に、`DuckDB` の読み方による値の変化が残る。**この 2 項目の優先順位を決める判断材料**にする（この項目では決めない）。

### 16.7 別件

この調査で、コードの変更が要る別件は見つかっていない。形式ごとの実装は、この案を見てから別項目にする（この項目では積まない）。

### 16.8 確認していないこと

- Go のライブラリ（`apache/arrow-go` など）での Parquet の決定性と、行グループを内容で区切る書き出しの実装。ここで確かめたのは `pyarrow` 26.0.1 と `duckdb` 2.0.0 だけである。
- ライブラリの版をまたいだ Parquet の決定性（版を上げたときに、ページの中身まで変わるか。`created_by` が変わることだけは確認した）。圧縮ファイルの版をまたぐ差。
- 圧縮した Parquet を `git gc` した後の pack の増分。`gc` の前（loose object）の大きさ。
- Parquet の key-value メタデータにテーブルごとの型を入れたときの決定性。Parquet の `TIME` の論理型で 24 時間を超える値を表せるか。
- JavaScript の `Number` での 2^53 超の整数の丸め（`node` が無かった）。
- ClickHouse、StarRocks、Doris が、ここで作った CSV・JSON Lines・Parquet を実際に読んだときの値（`duckdb` と `pyarrow` でしか読んでいない）。
- 数千万行の表での書き出しの速さ、メモリ、ファイルの大きさ。実験は 20,000 行である。
- MySQL に実際に接続して読んだ値での確認（この節は、MySQL の型の端の値を Python で作った）。

### 16.9 実装（B-256）

JSON Lines の本体を実装した。CLI は `--format sql|jsonl`（既定 `sql`）。`jsonl` のファイルは `<db>.00-schema.json` と `<db>.10-data.<table>.jsonl` で、`--rows-per-file` は SQL と同じ切れ目（`sqlvalue.Literals` の行文字列に対する、キーの列または行全体のハッシュ）と番号の規則（`.0001` から、4 桁以上）を使う。形式を切り替えると、前の形式のファイル（`.sql` と `.jsonl`、`00-schema.sql` と `00-schema.json`）は同じデータベースの古いファイルとして消える。

- 値の表し方（`schema.json` の `formats` と列の `format`）: `number`（TINYINT〜INT と UNSIGNED、YEAR、FLOAT、DOUBLE、REAL。`-0` は `-0.0`、ZEROFILL と YEAR 0000 の先頭の 0 は落とす）、`decimal-string`（BIGINT、DECIMAL、NUMERIC、BIT。BIT の幅は列の型）、`hex-string`（BINARY、VARBINARY、BLOB 系、GEOMETRY、VECTOR。大文字 16 進）、`date-time`（DATE、DATETIME、TIMESTAMP、TIME。MySQL のテキスト表記）、`string`（CHAR、VARCHAR、TEXT、ENUM、SET、JSON。UTF-8 のまま）。`NULL` は `null`、空文字は `""`。不正な UTF-8 の値と、元のバイト列を持つ値（B-233 の経路）は、値を出さないエラーにする。
- `schema.json` は表名順・列順で、`database`、`format`（`mysqldance-jsonl-1`）、`formats`、`null`、`text`、`tables` を持つ。列は `name`、`type`（`COLUMN_TYPE`）、`nullable`、`charset`、`format`。生成列は出力せず警告する。ビューは出力せず、1 つずつ警告する。索引・主キー・外部キー・CHECK 制約は `schema.json` に載せない（B-302）。
- `--git-commit` は併用できる。`--latin1-as` は SQL と同じく値を UTF-8 に復号し、その列の `charset` は `utf8mb4` になる。`--definer` と `--sql-security` は、ほかの非 MySQL target と同じく効かない。
- 併用できない指定は使い方のエラーにする: `--target` を明示、`--compress gzip`、`--archive tar`、`--summary`、マスク（`--mask-rules`、`--salt-file`、`--mask-context`、`--strict-columns`、`--strict-rules`、`@mask:` タグ）、`--rows-per-insert` を明示、`--max-insert-bytes` を明示、`--no-transaction`、`--replace-unmappable`。
- `scan --dump-dir` と `scan-k --dump-dir` は JSON Lines のディレクトリをエラーにする（黙って空の結果にしない）。
- 後続項目: B-299（マスクと `@mask:` タグ）、B-300（`--compress gzip` と `--archive tar`）、B-301（`--summary`）、B-302（`schema.json` に列以外を載せるか）。B-155 と B-156 はこの出力を判断材料にする。
- 確かめていないこと: 実際の OLAP の DBMS（DuckDB、ClickHouse など）でこの出力を読んだ値。`schema.json` の `format` を読んで取り込む道具は作っていない。

## 17. git との連携（commit と履歴の整理）の設計案（B-084）

確認日: 2026-11-17。コードは変えていない。**この節は案であり、実装を決めるものではない**（実装は 17.8 の項目）。結論は 17.8。2 節の【決定】（「履歴整理は git 側の仕事でツールは関与しない」）を、実験で確かめ直す。

### 17.1 今の状態

- README と 1 節は、出力ディレクトリを git で管理する使い方を勧める。本ツールは git を呼ばない。
- 出力先に `.git` があってもよい。ダンプが触るのは、自分の名前のファイル（`<db>.00-schema.sql` など。`ownedEntries`）と、自分の一時ファイル（`.mysqldance-*.tmp`）だけで、ほかのファイルと `.git` は読まず消さない。実機で、出力先そのものを git のリポジトリにして 12 回ダンプしても、`.git` は壊れなかった。変更のないデータを続けてダンプすると、`git status` は 0 行だった（決定性の 5 節のとおり）。
- ダンプが失敗したとき、README の「Failure handling」は、commit の最中の失敗だけ「出力が新旧の混在になりうる。git 管理なら前の状態に戻す」と言う。つまり**今の README は、利用者が commit 済みの状態から始めること**を前提にしている。
- 個人情報を含みうること、`--file-mode` と `--dir-mode`、`--exclude-table`（B-119。表ごと外す）は、README に既にある。列だけを伏せる機能は無い（README と `docs/backlog/` に該当なし）。

### 17.2 実験の方法

- 環境: git 2.47.3、MySQL 8.4（Docker、`task sample:big` で `ROWS=300000 ROWSIZE=short` の 3 表（`int_short`、`str_short`、`nokey_short`）、これに個人情報を模した `users` と `orders`（各 5,000 行）を足した）、本ツールは `origin/main` の `a2ba2dd`。1 回のダンプの作業ツリーは **32.19 MiB**（約 90 万行）。
- 容量の実験: ダンプを `git init` した出力先に書いて commit し、行を少し変えて（1 回ごとに更新約 600 行、追加 100 行、削除約 100 行。**全体の 0.1% 未満**）、これを **12 回**重ねた。できた履歴を複製して、方法ごとの `.git` の大きさを比べた。
- 削除の実験: 上の履歴から、1 人分の行を全 commit から消し、ローカルの bare リポジトリを共有のリモートに見立てて、残るものを調べた。
- commit の実験: 実際の `git` に、本ツールが起こしうる状況（17.3 の表）を作って commit させた。
- 試験用のリポジトリはすべてスクラッチに作り、このリポジトリの履歴には触れていない。使い捨てのスクリプトは残していない。

### 17.3 `--commit` の案

**入れる場合の形**（実験で確かめた git の挙動に基づく）:

| 状況（実機での結果） | 案の扱い |
| --- | --- |
| 出力先が git のリポジトリの外（`git rev-parse --show-toplevel` が 128） | **ダンプの前に**使い方のエラーにする（「Failure before anything is read」と同じ。DB にもつながない） |
| 出力先が `.gitignore` の対象（`git add` は 1 を返すが、`git status` には何も出ない） | ダンプの前に `git check-ignore` で見つけて、エラーにする（ダンプの後だと、ファイルは書かれたのに commit だけ失敗する） |
| 出力先に別の作業の staged な変更がある（パスを付けない `git commit` は、無関係な `app/main.go` も commit に入れた） | `git commit` にパスの一覧を渡す（`--only`。無関係な staged は commit に入らず、staged のまま残った） |
| 出力先に本ツールのファイルでないもの（`README.txt` など）がある | `git add -A .` ではなく、**書いたファイルと消したファイルの一覧だけ**を stage する。一覧は本ツールが知っている（`written` と、`removeStale` が消した名前）。`--pathspec-from-file=- --pathspec-file-nul` に標準入力で渡すと、5,000 ファイルのうち 502 個の一覧でも 0.11 秒で、`README.txt` は commit に入らず、未追跡のままだった。**一度も追跡されたことのないファイルを一覧に入れると `fatal: pathspec ... did not match` で失敗する**ので、消したファイルは追跡されているものだけを入れる |
| 出力先の本ツールのファイルに、ダンプ前から未 commit の変更がある | ダンプの前にエラーにする。ダンプで上書きされ、前の状態に戻せなくなる（README の「git から戻す」が使えない） |
| 変更が無い（`git commit` は 1 を返し、`nothing to commit`） | stage の後に `git diff --cached --quiet -- <一覧>` で調べ、変更が無ければ commit せず、`INFO` を 1 行出して終了コード 0 |
| pre-commit フックが失敗する（commit は 1。`--no-verify` なら通る） | **`--no-verify` を付けない**。利用者のフックが拒否したなら、それが利用者の決めた方針である。失敗は下の「commit の失敗」へ |
| `user.name` と `user.email` が無い（128、`Author identity unknown`）、署名が要るのに署名できない（128） | 本ツールは `-c` で git の設定を上書きしない。そのまま失敗にする |
| detached HEAD（commit はできるが、ブランチが無いので、切り替えると commit が見えなくなる）、rebase の途中（commit は 0 で通るが、rebase は止まったまま） | ダンプの前にエラーにする（`.git/rebase-merge` などは `git rev-parse --git-path` で探す） |

- **外部の `git` コマンドを呼ぶ**。ライブラリ（go-git など）にしない。フック、`user.*`、署名、`.gitattributes` などの、利用者の git の設定を**そのまま**効かせられるのは、本物の `git` だけである（go-git の挙動は試していない）。`go.mod` に、大きな依存を足さずに済む（今の直接の依存は DB ドライバ 3 つと `x/sys`）。`git` が `PATH` に無ければ、ダンプの前にエラーにする。環境変数 `GIT_DIR`、`GIT_OBJECT_DIRECTORY` などが残っていると、別のリポジトリや設定を指す（フックの中から呼ぶとき）ので、本ツールは `git -C <出力先>` で呼び、これらを外す（外す一覧は `2026-11-27-git-generations.md` 10 節。`GIT_OBJECT_DIRECTORY`、`GIT_COMMON_DIR` などは手で設定した単体テストで確かめた。フックの中からの実行は試していない）。
- **commit の失敗**: ダンプは成功しているので、ファイルは書かれたまま、終了コード 1 で、「ダンプは書けたが commit できなかった。`git` のエラーはこれ。手で commit するか、`git restore` で戻す」と言う。ダンプをやり直さなくてよい。終了コードは今までどおり 0 と 1 だけ。
- **commit するのは、ダンプが成功したときだけ**。失敗（commit の前）なら、出力先は変わらないので、commit するものがない。
- **コミットメッセージ**: `--commit-message`（既定は `mysqldance: dump <DB 名の一覧>`）。本文に、B-083 の差分の要約（15 節。`--summary` の実装は B-129〜B-132）を入れられる。時刻、ホスト名、利用者の名前は入れない（時刻は git が持つ。commit の木の ID は、ファイルの内容だけで決まる）。メッセージは出力ファイルではないので、決定性（5 節）には関わらない。
- **`git push`、タグ、ブランチの作成、`git gc` は入れない**。認証と、リモートの方針（保護されたブランチ、署名の必須）が要り、失敗の種類が増える。commit の後に利用者のスクリプトで行う。

**入れない場合（README のスクリプト）との比較**: 同じことは、出力先を専用のリポジトリにして、`mysqldance ... && git add -A && git diff --cached --quiet || git commit -m "dump $(date -u +%F)"` の 1 行でできる。`README.txt` の巻き込みと、別の staged の混入は、専用のリポジトリなら起きない。本ツールに入れる意味は、**(1) ダンプの前に検査できること、(2) 書いたファイルと消したファイルを正確に知っていること、(3) 要約をメッセージにできること**で、どれも小さい。リポジトリを共有する運用（出力先がアプリのリポジトリの下）で意味が大きい。

### 17.4 履歴の整理（容量）

方法と、12 回の commit の後の `.git` の大きさ（実機。1 回のダンプの作業ツリーは 32.19 MiB）:

| 方法 | `.git` の大きさ | 手順と注意 |
| --- | --- | --- |
| そのまま（`gc` なし） | **156.70 MiB** | loose object のまま。1 回の commit で約 13 MiB 増える。**`git gc --auto` は動かなかった**（オブジェクトが 76 個しか無く、既定の `gc.auto`（6700 個）に届かない）。ファイルが少なく大きい本ツールの出力は、自動の `gc` に頼れない |
| `git gc` | 12.19 MiB（3.0 秒） | delta 圧縮で 1/13 になる。**最初に勧めるのはこれ** |
| `git gc --aggressive --prune=now` | 10.08 MiB（5.1 秒） | 1 回分のダンプだけの履歴（下の「全部を 1 commit に」）が 10.02 MiB なので、12 commit 分の履歴が、1 commit 分より **0.06 MiB** 増えただけだった（変更が 0.1% 未満のとき） |
| 浅いクローン（`git clone --depth 1`） | 10.02 MiB | 履歴を取らないクローン。そこから commit して push できた（リモートの履歴は 12 commit から 13 commit に伸びた）。**`git diff HEAD~1 HEAD` は 128 で失敗する**（親が無い）ので、差分のレビューには向かない。ダンプを取って push するだけの役目（CI など）に向く |
| 部分クローン（`--filter=blob:none`） | 10.01 MiB | 差分も見られ、push もできた。ただし `git log -p -3` で、**過去の blob を取りに行き、39.83 MiB に増えた**（取った分だけ。ネットワークが要る）。リモートが `uploadpack.allowFilter` を許す必要がある |
| 全部を 1 commit に（`--orphan` で切り直し、古いブランチを消し、reflog を消して `gc --prune=now --aggressive`） | 10.02 MiB | 履歴が無くなる（`git log` は 1 行）。**リモートは強制 push が要る**。ほかの人のクローンは繋がらなくなる（17.5 の実験と同じ） |
| 直近 3 commit だけ残す（`git commit-tree HEAD~3^{tree}` で根を作り、`git rebase --onto`、`gc --prune=now`） | 10.04 MiB | 同上。切り直した後のリポジトリにダンプしても、`git status` は 0 行（出力は履歴の形に関わらず同じ） |

読み取れること:

- **今の変更の割合（0.1% 未満）では、履歴は容量の問題にならない**。主なコストは「1 回分のダンプ」（約 10 MiB。圧縮後）で、`git gc` をしないことのほうが問題である（156.70 → 12.19 MiB）。履歴を切るのは、`gc` と浅い・部分クローンでは足りないとき（1 回のダンプが非常に大きい、リモートの容量の上限）に限ってよい。
- **確かめていないこと**: 変更の割合が高いとき（数 % から数十 %）、本ツールを上げた後の最初のダンプ（README の `INSERT` の区切りの説明にある「一度だけ大きい差分」）、数百 commit の履歴。`git gc` が効くのは「行が同じ並びで残る」ことによるので、割合が高いとき、どれだけ膨らむかは、この実験では分からない。
- **`INSERT` を内容で区切る（4.2）ことが、`git` の delta を効かせる**（行の位置がずれない）。

**ツールに入れる場合の安全策**（入れない結論なので、案として）: 履歴の書き換えは取り返しがつかない（`gc --prune=now` の後は、reflog にも残らない）。入れるなら、**`--yes` のような確認の必須化**、実行前に `git bundle create` でのバックアップ（試していない）、リモートに未 push の commit が無いことの確認（`git status -sb` の ahead / behind）、保護されたブランチへの強制 push の失敗の扱い、が最低限要る。それでも、**ほかの人のクローンと、リモートの方針（ツールからは見えない）**が残る。

### 17.5 個人情報の削除要請

「この人のデータを、過去のダンプからも消す」。**`git revert` では消えない**（過去の commit に残る）。履歴を書き換える必要がある。

**行を 1 つずつ消せるのは、本ツールの 1 行 1 レコードの形のおかげ**（`mysqldump` の extended-insert は 1 行に数万行が並び、行を単位に消せない）。ただし、`INSERT` の最後の行（`;` で終わる）を消すと、前の行の末尾の `,` を `;` に直さないと、SQL が壊れる。1 つの `INSERT` に行が 1 つなら、`INSERT INTO` の行ごと消す。この場合（途中の行、最後の行、最初の行、1 行だけの文、存在しない行）を、小さな Python のスクリプトで書き、合成した入力で確かめた。

実験した手順（`git filter-branch`。`git filter-repo` は、取得が許されず試していない）と結果。対象は `users` の 2 人（途中の行と、`INSERT` の最後の行）と、`orders` の対応する行:

1. **DB から消す、または `--exclude-table` を付ける**。これをしないと、次のダンプで戻ってくる。
2. **探す**: `git log --all --oneline -S'user1234@example.com'`（`-S` は、その文字列が増減した commit だけを出す。実験では、2 人とも最初の 1 commit だけが出た。行は全 12 commit のファイルに残っている）。関連する表（外部キー、ログ）の行も、キーで探す。
3. **書き換える**: `git filter-branch --tree-filter '<行を消すスクリプト>' -- --all`（12 commit、32 MiB の作業ツリーで、実験は問題なく終わった）。**この時点で、旧い履歴はまだ残っていた**: `refs/original/...` から辿れ、reflog（`HEAD@{1}`）に残り、旧い blob はオブジェクトに残っていた。
4. **後片付け**: `refs/original` を消し、`git reflog expire --expire=now --all`、`git gc --prune=now`。結果: 全 12 リビジョンで、メールアドレスの `git grep` は **0 件**、`git log -S` も 0 件、旧い blob は無く、`git fsck --unreachable` も何も出さなかった。
5. **リモートへ**: `git push --force`。**強制 push の直後も、リモートに旧い blob は残っていた**（辿れないが、サーバーの `gc` まで残る）。リモートで `gc --prune=now` をして、消えた。ホスティングのサービスでは、旧い commit の SHA を指定した表示、フォーク、プルリクエストの参照がキャッシュに残りうる。**これは試していない**。サービスの削除の手続きに従う。
6. **ほかのクローン**: 更新されていないクローンには、**データが残る**（`git log -S` で 1 commit）。`git pull --ff-only` は 128 で失敗する。作り直させ、古いクローンを消してもらう。古いクローンから push し直されると、データが戻る。
7. **次のダンプ**: 削除した後の DB から、書き換え後のリポジトリにダンプすると、差分は `INSERT` の境界の 1 か所だけだった（`1 insertion, 2 deletions`。消した行の前の行が、書き換えでは `;` に直されたが、新しいダンプでは `,` で次の行に続くため。境界は行の内容で決まる（README の `INSERT` の区切り）ので、消した行が境界だと、前の行の扱いが変わる）。commit した後で、もう一度ダンプしても、`git status` は 0 行。**書き換えた過去のファイルは、有効な SQL だが、その時点の DB を新しくダンプしたものとバイト単位では一致しない**（決定性は、ダンプの出力についての約束である）。

**git の外に残るもの**: 作業ツリーのバックアップ、CI の成果物、`docker-entrypoint-initdb.d` に入れたダンプを含むイメージ。この手順では消えない。

**ツールに入れるか**: 入れない。書き換えはリモートとほかのクローンに及ぶ（ツールから見えない）。行を消す小さなスクリプトと、手順を README に書く（案。`scripts/` に置く）。

### 17.6 `--commit` を使わない運用との組み合わせ

- ダンプを取るだけのマシンは、浅いクローンか部分クローン（17.4）で足りる。
- 圧縮したアーカイブ（B-085）は、`git` の delta が効かず、git 管理には向かない。この節は、展開した SQL のままの出力が対象である。
- 1 つのデータファイルが大きすぎるとき（ホスティングの 1 ファイルの上限）は、README の「Splitting large tables」（行の内容での区切り）で小さくできる。上限の値は確認していない。

### 17.7 他の項目への影響

- **B-083 / B-129〜B-132（差分の要約）**: `--commit` のメッセージの本文の材料になる。`--commit` は要約に依存しない（`--summary` が無いときは 1 行のメッセージにする）。
- **B-085（アーカイブと圧縮）**: 圧縮したファイルは `--commit` の対象にしない（出力がディレクトリでなくなる）。
- **README**: 実装の項目で、「Git」の節に、`git gc`、浅い・部分クローン、17.4 と 17.5 の手順を書く。この項目では README を変えない。

### 17.8 結論

- **ツールに入れるもの**: **`--commit` と `--commit-message` だけ**（17.3。外部の `git`、書いたファイルと消したファイルだけの stage、ダンプの前の検査、成功したときだけ、`--no-verify` なし、push しない）。小さいが、「出力先を共有のリポジトリにする」運用と、事前検査に意味がある。
- **README の手順にとどめるもの**: `git gc`（**最初に勧める。自動の `gc` は動かない**）、浅い・部分クローン、履歴の切り直し（確認と、バックアップの `git bundle`）、個人情報の削除（17.5）、`git push`、定期実行。履歴の書き換えと削除は、**ツールに入れない**（2 節の【決定】は正しかった）。
- **積むならこの項目**: 「`--commit` と `--commit-message` を足す」。概要: 出力先が git の作業ツリーのとき、ダンプの成功後に、書いたファイルと消したファイルだけを stage して commit する。ダンプの前に、リポジトリの外、`.gitignore`、detached HEAD、rebase の途中、本ツールのファイルの未 commit の変更をエラーにし、変更が無ければ commit しない。受け入れ条件は 17.3 の表の 9 行を、実機の `git` で 1 つずつ確かめること。依存: なし（B-132 があれば、メッセージの本文に要約を入れる）。実装は別の項目に積まない（この項目の指示）。

### 17.9 確認していないこと

- 変更の割合が高いとき（数 % 以上）と、数百 commit の履歴での、`git gc` の後の大きさ。本ツールを上げた直後の、全行が変わるダンプ。
- `git filter-repo`（取得できなかった）、BFG。go-git の挙動。`git bundle` でのバックアップ。
- 実際のホスティング（GitHub など）の、1 ファイルと容量の上限、強制 push の制限、削除した commit のキャッシュ、フォーク。ここで試した「リモート」はローカルの bare リポジトリだけ。
- 署名が成功する場合（失敗の場合だけ試した）。git のフックの中から呼ぶときの挙動（`GIT_OBJECT_DIRECTORY` などを手で設定する場合は、単体テストで確かめた）。同じリポジトリへ 2 つのダンプが同時に commit するときの `index.lock`。
- `core.autocrlf` と `.gitattributes`（`text=auto`）が、ダンプのファイルの改行を変えるか（Windows）。Git LFS。サブモジュール。大文字小文字を区別しないファイルシステム。
- 試験データは 3 表の短い行（30 万行ずつ）と、個人情報を模した 2 表で、BLOB を含む行（`ROWSIZE=large`）の大きなダンプでは試していない。

## 18. TLS の下限を下げるオプションの設計案（B-082）

確認日: 2026-11-17。コードは変えていない。**この節は案であり、実装を決めるものではない**（実装は 18.7 の項目）。番号が 17 でないのは、17 節を B-084 が使う予定だったからである（17 節は B-084 の設計案）。

### 18.1 今の状態

- `internal/source/tls.go` の `tlsConfig` が作る `tls.Config` は、4 か所（`preferred`、`verify-identity`、`verify-ca` と CA 付きの `required`、CA 無しの `required`）すべてで `MinVersion: tls.VersionTLS12` を置き、`CipherSuites` は置かない（Go の既定の暗号スイート）。
- 使った Go は `go.mod` と同じ 1.26.0。Go 1.22 から、既定の暗号スイートに **RSA 鍵交換**（`TLS_RSA_WITH_*`）が入らない（`GODEBUG=tlsrsakex=1` で戻る）。つまり本ツールが TLS につながらない原因は、**プロトコルの版**（1.0 / 1.1 しか話さないサーバー）と**暗号スイート**（RSA 鍵交換しか持たないサーバー）の 2 つがあり、別々に効く。

### 18.2 実機での確認

方法: Go 1.26.0 の `database/sql` と `go-sql-driver/mysql` v1.10.1 で、`tls.Config{InsecureSkipVerify: true}` に `MinVersion`（1.0 / 1.1 / 1.2）と `CipherSuites`（置かない = 既定、置く = `tls.CipherSuites()` と `tls.InsecureCipherSuites()` の全部）を変えて接続し、`SELECT VERSION()` が返るかと、`Ssl_version` / `Ssl_cipher` を見た。サーバーは `mysql:5.5`（5.5.62）、`mysql:5.6`（5.6.51）、`mysql:5.7.21`、`mysql:5.7.44`（すべて `--platform linux/amd64`）。5.5 と 5.6 は公式イメージが TLS 無効なので、自作の CA とサーバー証明書（RSA 2048。秘密鍵は従来の RSA 形式）をコンテナにコピーして `have_ssl = YES` にした。5.7.21 と 5.7.44 は自動生成の証明書を使った。サーバー側の `tls_version` は、5.7.21 が `TLSv1,TLSv1.1`、5.7.44 が `TLSv1,TLSv1.1,TLSv1.2`（5.5 と 5.6 には変数がない）。

結果（`min` は `MinVersion`。`既定` は `CipherSuites` を置かない、`全部` は上の全部を置く）:

| サーバー | `min=1.2` 既定（今の本ツール） | `min=1.0` 既定 | `min=1.0` 全部（`GODEBUG` なし） | `min=1.0` 既定 + `GODEBUG=tlsrsakex=1` |
| --- | --- | --- | --- | --- |
| 5.5.62 | `unexpected EOF` | `unexpected EOF` | **通る**（`TLSv1`、`AES256-SHA`） | **通る**（同じ） |
| 5.6.51 | 通る（`TLSv1.2`、`ECDHE-RSA-AES128-GCM-SHA256`） | 同じ | 同じ | 同じ |
| 5.7.21 | `unexpected EOF` | `unexpected EOF` | **通る**（`TLSv1.1`、`AES256-SHA`） | **通る**（同じ） |
| 5.7.44 | `remote error: tls: handshake failure` | 同じ | **通る**（`TLSv1.2`、`AES128-GCM-SHA256`） | **通る**（同じ） |

読み取れること（すべて上の実験で確かめた）:

- **5.5.62 は TLS 1.0 までで、5.7.21 は 1.1 までを話し、どちらも選んだのは `AES256-SHA`（RSA 鍵交換、CBC、SHA-1）だった**。版を下げるだけでは通らない（`min=1.0` 既定は `unexpected EOF`）。RSA 鍵交換のスイートを足して初めて通る。`min=1.1` で 5.5.62 に、`min=1.2` で 5.7.21 に、スイートを全部置いてつなぐと `tls: server selected unsupported protocol version 301`（5.7.21 は `302`）で、サーバーが選んだ版が下限より低いことを示す。
- **Go の標準ライブラリだけで通る。`GODEBUG` は要らない**。クライアントの `MinVersion` を明示すれば TLS 1.0 / 1.1 を話せ（`tls10server` は Go の文書ではサーバー側の既定に効く設定で、クライアントの今回の実験には要らなかった）、`CipherSuites` に RSA 鍵交換のスイートを明示すれば `tlsrsakex` の設定に関わらず使える（`GODEBUG` を空にして通った）。
- **5.7.44 は版を下げる必要がなく、スイートだけが要る**（`min=1.2` のまま、スイートを足すと `TLSv1.2` / `AES128-GCM-SHA256` で通る。今の README の `GODEBUG=tlsrsakex=1` の回避策と同じ効果）。したがって、版とスイートは**別の設定**にした方が、必要な緩め方だけを選べる。
- **5.6.51 は何も変えずに通る**（証明書を設定すれば。設計書 11 節の B-079 の記録と一致）。5.6 の `min=1.0` でも、選ばれたのは `TLSv1.2` で、Go は版を下げても、サーバーと合意できる**一番高い版**を使う。
- 症状の見分け方: サーバーが ClientHello を黙って切る（版かスイートが合わない）と `unexpected EOF`（5.5.62、5.7.21）、サーバーがアラートを返すと `remote error: tls: handshake failure`（5.7.44）になる。どちらも、原因（版かスイートか）がメッセージからは分からない。`--ssl-mode preferred` でも、サーバーが TLS を使えると言った後のハンドシェイクの失敗は、平文に戻らずエラーになる（設計書 11 節の B-080 の記録。今回の実験は `required` 相当の接続だけで、`preferred` では試していない）。
- **Go は DHE（有限体の Diffie-Hellman）のスイートを持たない**。今回のサーバーはどれも RSA 鍵交換か ECDHE を受けたので問題にならなかったが、DHE しか許さない設定のサーバーには、スイートを足してもつながらない（確認はしていない）。

### 18.3 平文（`--ssl-mode disabled`）との比較と、下げることのリスク

| 観点 | 平文 | TLS 1.0 / 1.1 + RSA 鍵交換（案のフラグ） | TLS 1.2 以上（今の既定） |
| --- | --- | --- | --- |
| 通信の盗み見（受け身の攻撃者） | 認証のやり取りと全行が見える | 暗号化される | 暗号化される |
| 過去の通信の保護（前方秘匿性） | なし | **なし**（RSA 鍵交換。サーバーの秘密鍵が後で漏れると、記録した通信を解読できる。ダンプは個人情報を含みうる） | ECDHE のスイートならあり |
| 暗号の強さ | なし | CBC と SHA-1。**TLS 1.0 / 1.1 は RFC 8996 で廃止**。BEAST や Lucky 13 のような既知の攻撃は、通信に介入できる攻撃者を要する（バッチの 1 接続で成り立つかは確認していない） | 現行の標準 |
| 通信の改ざん・なりすまし（能動的な攻撃者） | 防げない | `preferred` と、CA 無しの `required` は**サーバーを認証しない**ので、防げない（平文と同じ）。`verify-ca` と `verify-identity` なら防げる | 同じ |
| 利用者の誤解 | なし | 「暗号化している」と思い込みやすい | — |

- **利点**: 受け身の盗み見に対しては、平文より常に強い。古いサーバーを使い続けるしかなく、ダンプは必要なとき（移行、バックアップ）に、同じネットワークの外を通らざるをえない場合に意味がある。
- **リスク**: 古い版と、前方秘匿性のないスイートを、本ツールが**進んで受け入れる**こと。能動的な攻撃者がいる経路では、サーバーを認証しない `preferred` / `required` は、版を下げなくても、平文と同じ強さしかない。下限を下げたときに推すのは、`verify-ca`（サーバーの CA を `--ssl-ca` で渡す）である。
- **サーバーの版を上げる、または経路を変える方が良い場合**: SSH トンネル（`ssh -L`）、`stunnel` などの TLS を終端する中継、VPN、同じホストで `--socket` を使う、がある。これらが使えるなら、下限を下げるより先に勧める。

### 18.4 フラグの案

**2 つの独立したフラグ**にする。版と暗号スイートは別々に必要になる（18.2 の 5.7.44）。

| フラグ | 値 | 既定 | 効果 |
| --- | --- | --- | --- |
| `--tls-min-version` | `1.0`、`1.1`、`1.2`、`1.3` | `1.2`（今と同じ） | `tls.Config.MinVersion` を置く（4 か所とも同じ値）。`1.3` を指定できるのは、下限を**上げる**用途のため |
| `--tls-legacy-ciphers` | 真偽値 | 偽（今と同じ） | `tls.Config.CipherSuites` に、Go の既定のスイートに加えて RSA 鍵交換のスイート（`TLS_RSA_WITH_AES_128_CBC_SHA`、`..._AES_256_CBC_SHA`、`..._AES_128_GCM_SHA256`、`..._AES_256_GCM_SHA384`、`..._AES_128_CBC_SHA256`）を足す。**3DES、RC4 は足さない**（今回のサーバーはどれも要らなかった）。TLS 1.3 のスイートには効かない |

- **`--ssl-mode` との関係**: 2 つとも**TLS を使うモードでだけ**指定できる。`disabled` との組み合わせと、`preferred` を Unix ソケットで使う（TLS を使わない）組み合わせは、**起動時のフラグ検査でエラーにする**（`--ssl-ca` と `preferred` の組み合わせを `ValidateSSL` が拒否するのと同じ形。黙って無視しない）。`preferred`（既定）とは組み合わせられる。ただし、**下限を下げた利用者は暗号化を求めている**ので、README では `--ssl-mode required` 以上を勧める（`preferred` は、サーバーが TLS を持たないとき、警告もなく平文になる。設計書 11 節の B-079 の記録）。
- **版を下げたときに、暗号スイートを自動では足さない**: 5.5.62 と 5.7.21 には 2 つのフラグが要り、手間が増えるが、挙動が暗黙にならず、README と警告の文面を書き分けられる（案 B: `--tls-min-version` を 1.2 未満にしたら、スイートも足す。使う側の手間は減るが、5.7.44 のように版を下げずスイートだけが要る場合に別のフラグが結局要る）。
- **失敗時に版やスイートを自動で下げて再試行しない**（「平文に黙って落とさない」と同じ考え方）。下げるかどうかは、利用者が決める。
- **ハンドシェイクが失敗したときのエラーのヒント**: フラグを指定していないときの TLS のハンドシェイクの失敗には、「サーバーが TLS 1.0 / 1.1 か、RSA 鍵交換のスイートしか持たないかもしれない。`--tls-min-version` と `--tls-legacy-ciphers`（18 節。リスクは README を参照）か、`--ssl-mode disabled`（平文）を検討する」という 1 行を足す。見分けは 18.2 のとおりメッセージからはできないので、**原因を断定せず、両方を挙げる**。どのエラーを対象にするかは実装の項目で決める。
- **警告**: どちらかのフラグが既定から変わったとき、`slog.Warn` で 1 回出す（B-087 / B-088 のログの形）。文面（案）: `TLS 1.0/1.1 and RSA key exchange are deprecated and offer no forward secrecy; the dump may contain personal data. Prefer --ssl-mode verify-ca with --ssl-ca, an SSH tunnel, or a newer server.` あわせて、つないだ後に `SHOW SESSION STATUS LIKE 'Ssl_version'` と `'Ssl_cipher'` の結果をログに出す案もある（13 節の C02 が使う方法と同じで、実験でも使った）。
- **README の警告**（案。TLS の節に足す）: `--tls-min-version 1.0` or `1.1` and `--tls-legacy-ciphers` let mysqldance talk to old servers (MySQL 5.5 and 5.7.21 or earlier) over an encrypted but weak connection. TLS 1.0 and 1.1 are deprecated (RFC 8996), and RSA key exchange has no forward secrecy: a later leak of the server's private key lets someone who recorded the traffic read the dump. It is still better than `--ssl-mode disabled`, but it is **not** safe on an untrusted network. Use `--ssl-mode verify-ca` with `--ssl-ca` so the server is authenticated, and prefer an SSH tunnel or a newer server when you can.

### 18.5 `GODEBUG` との関係

- `GODEBUG=tlsrsakex=1`（今の README の回避策。統合テストでも使う）は、プロセス全体に効く環境変数で、コマンドラインから見えず、Go の将来の版で設定が外される可能性がある（Go の `GODEBUG` の互換方針）。コードで `CipherSuites` を明示する案は、同じ効果をフラグ 1 つに閉じ込め、**Go の版に左右されない**。
- 実験では、`GODEBUG=tlsrsakex=1` と `min=1.0` の組み合わせでも通った（上の表の右端）。つまり、**フラグを実装しない場合の回避策**は、「コードを変えずに `GODEBUG` で RSA 鍵交換を戻す」では足りず（`GODEBUG` は暗号スイートだけを戻し、版の下限は下げない。`min=1.2` のまま `GODEBUG=tlsrsakex=1` を付けると、5.5.62 は `server selected unsupported protocol version 301`、5.7.21 は `302` で失敗した）、**下限を下げるコードの変更が要る**。5.7.44 だけは、`GODEBUG=tlsrsakex=1` で今のままつながる。
- 実装したら、`task test:integration:mysql57` の `GODEBUG=tlsrsakex=1` は `--tls-legacy-ciphers` に置き換えられる。README の 5.7 の TLS の注意（`GODEBUG` の回避策）も書き換える。

### 18.6 他の項目への影響

- **B-158（5.5.3 以降に対応する）**: 5.5.62 に**暗号化してつなぐ手段が、この案で得られる**（`--tls-min-version 1.0 --tls-legacy-ciphers`）。B-158 の README の注意（「TLS を使えず平文になる」）は、この項目の実装が先に入るなら「2 つのフラグを使えば TLS 1.0 でつながる」に変える。実装が後なら、B-158 は今のまま平文だけにする。
- **13 節の C02（`mysqldance check` の TLS の検査）**: 「`tls_version` が TLS 1.2 を含まない: warn（B-082 の結果を待つ）」の文面は、`--tls-min-version` と `--tls-legacy-ciphers` を挙げる形にできる。版や暗号スイートの不一致で起きうるハンドシェイクの失敗（接続の途中の切断を含む）では、推奨（13.5）を `--tls-min-version 1.0 --tls-legacy-ciphers` の 1 行にし（指定済みのフラグは勧めず、両方指定済みなら出さない。`--tls-min-version 1.3` のときも、`--tls-legacy-ciphers` と併用できず勧められるフラグがないので出さず、本文は下限が 1.3 であることを言う）、`--ssl-mode disabled`（平文）は本文の説明に残す。証明書の検証の失敗では版を下げる推奨を出さず、今までどおり `--ssl-mode disabled` を推奨する（B-262）。
- **5.6**: 下限を下げる必要はない（18.2）。

### 18.7 結論

- **要る**: 古いサーバー（5.5 と 5.7.21 以前）は、`--ssl-mode disabled`（平文）以外の選択肢が今はなく、実機で TLS 1.0 / 1.1 + RSA 鍵交換なら Go の標準ライブラリだけでつながることを確かめた。平文より、受け身の盗み見に対して常に強い。
- **フラグは 2 つ**（`--tls-min-version`、`--tls-legacy-ciphers`。既定は今と同じ）。`GODEBUG` に頼らない。リスクの警告を、README、`slog.Warn`、エラーのヒントの 3 か所で出す。
- **積むならこの項目**: 実装は別の項目に積んだ（B-159）。

- **実装した結果（B-159）**: 18.4 の 2 つのフラグを実装し、5.5.62、5.7.21、5.7.44 に自作の証明書を設定して、`--ssl-mode required` と `verify-ca` で、案の 5 つのスイートでダンプできることを確かめた（`task test:integration:tls`。平文のダンプとバイト単位で一致）。ヒントの対象は、実機で見た `unexpected EOF` と `handshake failure`、それに版が合わないときの 2 つの TLS のエラーにした。18.8 はこの結果に合わせて直した。

### 18.8 確認していないこと

- 下限を下げたつなぎ方での `verify-identity` の証明書検査と、`preferred` でのダンプ。大きなデータのダンプ（B-159 で確かめたのは、長い値を持つ小さい表のダンプと `verify-ca`。18.7）。
- どの RSA 鍵交換のスイートが最小限で足りるか（18.2 の実験で選ばれたのは `AES256-SHA`（5.5.62、5.7.21）と `AES128-GCM-SHA256`（5.7.44）。案の 5 つで足りることは B-159 で確かめた）。
- 5.5.62、5.6.51、5.7.21、5.7.44 以外のサーバー（5.5 の他の版、MariaDB 10.x の古い版、Percona、5.7.21 と 5.7.44 の間の版）、自動生成でない証明書（SHA-1 署名や 1024 ビットの RSA など、古い鍵を使うサーバー。5.5 と 5.6 は自作の RSA 2048 を使った）、Go 1.26.0 以外の版。
- 5.7.21 で TLS 1.0 そのもの（`min=1.0` でも、選ばれたのは `TLSv1.1`）。サーバー側が `TLSv1` のみのときは、5.5.62 の結果が代わりになる。
- `openssl s_client` での確認は、今回は結果が安定せず（`-starttls mysql` で、5.7.21 の TLS 1.1 を含め失敗と出た。Go では通っている）、使っていない。5.5.62 の `openssl s_client` の結果は 11 節の B-080 の記録にある。
- DHE しか許さない設定のサーバー（18.2）。

## 19. アーカイブと圧縮の出力の設計案（B-085）

確認日: 2026-11-17。コードは変えていない。**この節は案であり、実装を決めるものではない**（実装は 19.9 の項目）。記録先を 19 節にしたのは、17 節（B-084）と 18 節（B-082）が先に使っているため。

論点は 2 つある。**(1) 決定性**: 同じデータなら全ファイルがバイト単位で一致する（CLAUDE.md の不変条件）。圧縮とアーカイブの出力がこれを守れるか。**(2) 出力の形**: 出力がディレクトリでなくなったときの、古いファイルの削除と失敗時の扱い（README の「Failure handling」）。

### 19.1 前提にする現状

- 出力は 1 つのディレクトリで、各ファイルは `.mysqldance-NNNN.tmp` に書いてから、最後の commit で名前を変える（README の「Failure handling」。`internal/dump/dump.go` の `stage`）。古いファイルの削除（`removeStale`）が対象にするのは、`naming.Plan.IsOwned` が**名前の末尾が `.sql`**（データのファイル）か、固定の `*.00-schema.sql` などと一致するものだけである（`internal/naming/plan.go`）。**`.sql.gz` は今は「自分のファイル」と見なされない**。
- 各出力ファイルの書き込みは、`stage.open`（`internal/dump/dump.go`）が作る一時ファイル 1 つに、そのまま書く。書き込みを包む `dump.Options.FileWriter` があるが、**テストが書き込みの失敗を注入するための口**で、`io.Writer` を返すだけである。閉じる（gzip の末尾を書く）手段がないので、圧縮を足すには、同じ位置（`stage.open` と `tempFile.finish`）に、閉じる手段のある書き手を差し込む変更が要る。
- 圧縮に使える Go の標準ライブラリは `compress/gzip`、`compress/flate`、`compress/zlib`、`compress/bzip2`（読み出しのみ）である。**zstd と xz の圧縮器は標準ライブラリにない**（依存を足すことになる）。

### 19.2 実験の方法

確認日: 2026-11-17。**使い捨てのプログラム（Go の標準ライブラリの `archive/tar`、`compress/gzip`、`archive/zip` だけ。リポジトリの外に置き、このリポジトリに依存もコードも足していない）**で、同じ入力から出力を作り、SHA-256 を比べた。

- 入力: 5 ファイル（スキーマ 67 バイト、空、`INSERT` 風の 2 MiB、16 進の値の 300 KiB、4 KiB）。乱数は使わず、自前の線形合同法で作った。
- Go の版: `go.mod` の **1.26.0**（手元、linux/arm64）、Docker の `golang:1.21`（**1.21.13**）と `golang:1.27.1`（どちらも linux/arm64）。amd64 は 1.26.0 のバイナリを `GOARCH=amd64` で作り、`--platform linux/amd64` のコンテナで動かした。
- 復元: Docker の **`mysql:8.4`（8.4.13）と `mariadb:10.11`（10.11.19）**の `docker-entrypoint-initdb.d`。実際の出力は、本ツールをビルドして Docker の MySQL 8.4 / MariaDB 10.11 に接続して作った（20,000 行の `users`（`TEXT` に日本語・改行・引用符、`BLOB`、`NULL`、`DATETIME(6)`）と 50,000 行の `orders`（`BIGINT UNSIGNED` の大きい値、`DECIMAL(20,4)`））。復元した表を `CHECKSUM TABLE` で元と比べた。

### 19.3 決定的な出力にする条件（同じバイナリで 2 回）

同じバイナリで 2 秒空けて 2 回作り、バイト単位で比べた。「固定する」と書いたものを固定せず、ファイルシステムの値や現在時刻から作ると、2 回で変わった。

| 形式 | 固定する条件 | 確かめた結果 |
| --- | --- | --- |
| tar | 名前の順（バイト順）、`ModTime`、`Uid` / `Gid` = 0、`Uname` / `Gname` = 空、`Mode`、`Format`。ディレクトリのエントリは作らない | USTAR・PAX・GNU のどれも 2 回一致。**USTAR と PAX は同じバイト列**（拡張ヘッダーが要るときだけ PAX が書き足す）で、GNU は別。`os.Stat` から `tar.FileInfoHeader` で作ると 2 回で**一致しなかった** |
| gzip（ファイルごと） | `Header.Name` を空、`ModTime` をゼロ、圧縮レベルを固定。Go は `OS` バイトを `0xff` に固定で書く（システムの `gzip -n` は `0x03`） | 3 つのレベル（既定、最良、最速）とも 2 回一致。`Name` にファイル名、`ModTime` に現在時刻を入れると**一致しなかった**。ヘッダーの先頭 10 バイトは `1f8b 0800 0000 0000 00ff` |
| tar.gz | tar の条件 + gzip の条件 | 2 回一致 |
| zip | 名前の順、`Method`、`Modified`（UTC）を固定。コメントなし | `CreateHeader` で `Modified` を固定すると 2 回一致。`Modified` に現在時刻を入れると**一致しなかった**。**`Create`（`Modified` がゼロ）は 2 回一致するが、日付が `(1980, 0, 0, 0, 0, 0)` と読まれる（月と日が 0 で、有効な日付ではない）** |

- 作った `.gz`、`.zip`、`.tar` は、システムの `gzip -dc` で元の入力と一致し、Python の `zipfile` の `testzip()` と `tar -tv` で問題なく読めた（全ファイルの権限は `-rw-r--r--`、所有者は `0/0`）。
- 実験の時刻の固定値は `2000-01-01T00:00:00Z` で確かめた。値によって出力が壊れる仕組みはないので、実装は別の固定値を選んでよい（zip は DOS 日付の範囲 1980 年以降に限る。実験していない）。
- **システムの `gzip` や `pigz` で圧縮した `.gz` は、Go の出力とバイト列が違う**（`OS` バイトからして違う）。本ツールの外で圧縮する場合の決定性は、使うツールの版の範囲になる。

### 19.4 Go の版を変えたときに出力が変わるか

同じ入力で、固定した条件（19.3）のまま、版を変えた。ハッシュの先頭 8 バイトが同じかを見た。

| 出力 | 1.21.13 と 1.26.0 | 1.27.1 |
| --- | --- | --- |
| tar（USTAR・PAX・GNU） | 同じ | **同じ**（2,413,568 バイト） |
| zip の `Store`（圧縮なし） | 同じ | **同じ**（2,409,328 バイト） |
| gzip（既定、最良、最速、`HuffmanOnly`、`NoCompression`） | 同じ | **すべて違う** |
| tar.gz | 同じ | **違う** |
| zip の `Deflate` | 同じ | **違う** |

- **Go 1.27.1 で、`compress/flate` を使う出力のバイト列が変わった**。サイズの例（2 MiB の `INSERT` 風のファイル）: 既定 378,430 → 377,695、最良 372,149 → 367,411、最速 457,073 → 432,021、zip の `Deflate`（5 ファイル）523,002 → 530,788。空ファイルの gzip は 23 → 20 バイトになった。**`gzip.NoCompression`（圧縮なしの gzip）でも**、2,097,386 → 2,097,383 バイトで、バイト列は同じにならなかった。**原因（どの変更によるか）は調べていない**。1.21.13 と 1.26.0 が同じだったことから、1.22〜1.25 も同じかもしれないが、確かめていない。
- **Go の 1.26.0 では、arm64 と amd64 でバイト列が同じだった**（gzip の既定・最良・最速、tar、zip。`HuffmanOnly` と `NoCompression` は、amd64 の実験の後で足したので、amd64 では動かしていない）。
- したがって、**圧縮したファイルのバイト列を保証できるのは「同じ Go の版でビルドしたバイナリ」の範囲まで**である。リリースのバイナリ（goreleaser）は版を固定するので、リリースを上げるときに Go の版も上がると、同じデータの圧縮ファイルが変わりうる。**tar と zip の `Store` だけは版をまたいで同じだった**。

決定性を守る案（19.8 で選ぶ）:

| 案 | 内容 | 長所 | 短所 |
| --- | --- | --- | --- |
| A | 保証の範囲を「展開した内容は常にバイト単位で一致する。圧縮したバイト列は、同じ Go の版でビルドした同じバイナリの範囲で一致する」と README に書く | 標準ライブラリだけで済む。不変条件の核（展開した SQL）を守る | 版をまたいだ圧縮ファイルの比較（ハッシュで変更を検出する用途）はできない |
| B | 圧縮を `NoCompression` にする | — | **版をまたいで同じにならなかった**（19.4 の表）。圧縮の意味もない。**採らない** |
| C | `compress/flate` の写しを、版を固定して自前で持つ | 版をまたいで同じにできる | 保守が要る。**実験していない**。圧縮率を落とさない保証もない |
| D | 圧縮は本ツールの外（`gzip -n` など）に任せ、README に手順を書く | コードが増えない | 決定性は使うツールの版で決まる（19.3） |

**案 A を勧める**。展開した内容が一致することは、テストで確かめられる（下の 19.8）。

### 19.5 Git で扱えるか（1 行を変えたときの増分）

19.2 の 4.1 MiB（展開後）のダンプを `git commit` し、`users` のデータの中ほどの値を 1 つ変えて（`user-10000` → `user-10000-changed`）もう一度 `commit` し、それぞれ `git gc --aggressive` した後の pack の大きさを比べた（単位は KiB）。

| 形式 | 作業ツリーの大きさ | 1 回目の後の pack | 2 回目の後の pack | **増分** |
| --- | --- | --- | --- | --- |
| 展開した `.sql`（3 ファイル） | 4164 | 884 | 885 | **1** |
| ファイルごとの `.sql.gz` | 850 | 521 | 742 | **221** |
| `.tar`（圧縮なし） | 4168 | 885 | 885 | **0**（1 KiB 未満） |
| `.tar.gz` | 851 | 522 | 733 | **211** |
| `.zip`（`Deflate`） | 851 | 520 | 717 | **197** |

- **圧縮した形式は、1 行の変更で、変更した位置から後ろのバイト列が全部変わるので、`git` の delta が効かず、増分が大きい**（`.sql.gz` で約 221 KiB。変更した `users` の `.gz` は 531 KiB）。展開した `.sql` は 1 KiB で済む。17 節（B-084）の判断（git 管理には展開した SQL のままが向く）を、実測で裏付けた。
- **圧縮なしの `.tar` は増分が 0 KiB で、`git` の delta が効く**。ただし、`git diff` で行ごとの差分は読めない（バイナリのファイルとして扱われる）。
- 圧縮したファイルを git 管理しない前提で、転送や保管（時間、帯域、容量）のために使うのが筋である。この実験は 1 つの値の変更だけで、`gzip --rsyncable` のような差分向けの圧縮は試していない（Go の `compress/gzip` にない）。

### 19.6 復元（`docker-entrypoint-initdb.d`）

イメージの `docker-entrypoint.sh` を読み（`docker run --rm --entrypoint cat <image> /usr/local/bin/docker-entrypoint.sh`）、実際に復元した。

| 項目 | MySQL 8.4.13 | MariaDB 10.11.19 |
| --- | --- | --- |
| 受け付ける拡張子（`docker_process_init_files`） | `*.sh`、`*.sql`、`*.sql.gz`、`*.sql.bz2`、`*.sql.xz`、`*.sql.zst` | `*.sh`、`*.sql`、`*.sql.gz`、`*.sql.xz`、`*.sql.zst`（**`*.sql.bz2` はない**） |
| `*.sql.gz` で復元 | **できた**。本ツールが MySQL 8.4 から作った 3 ファイル（スキーマ、`orders`、`users`）を Go の `compress/gzip` で圧縮して置いた。`CHECKSUM TABLE` が元と**一致**（`users` 245666090、`orders` 1261322230。20,000 行と 50,000 行） | **できた**。MariaDB 10.11 から作った同じ形の 3 ファイルで、`CHECKSUM TABLE` が元と**一致**（同じ値。20,000 行と 50,000 行） |
| `*.tar`、`*.zip` | **無視**（実機で `ignoring ...` の警告が出て、復元されなかった） | 無視される（スクリプトの `*)` の分岐を読んだ。実機では試していない）。ただし下の `*.tar.gz` |
| **`*.tar.gz`** | 無視される（実機で `ignoring`） | **復元に使われず、物理バックアップ（`mariadb-backup`）の復元として扱われる**。`MARIADB_ROOT_PASSWORD` なしで起動して、`Can not move file ib_logfile0 to /var/lib/mysql//.restore/ib_logfile0: No such file or directory` で終了（終了コード 1）した（実機） |

- **圧縮した SQL だけが、そのまま置いて復元できる**。`*.tar` と `*.zip` は、どちらのイメージでも復元に使えない（展開してから置く）。
- **MariaDB のイメージは、`/docker-entrypoint-initdb.d` に `*.tar.gz` があると、物理バックアップの復元に入る**（実機で確認。スクリプトでは `*.tar.xz`、`*.tar.zst` も同じ分岐で、`docker_verify_minimum_env` がパスワードの設定の検査より先に分岐する。この 2 つと、パスワードを設定した場合は、スクリプトを読んだだけで試していない）。ダンプの tar.gz をそこへ置くと、別の処理が動く。**README に「アーカイブは `/docker-entrypoint-initdb.d` に置かず、展開してから置く」と書く必要がある**。
- **MySQL 8.4 のダンプは MariaDB に復元できなかった**（`ERROR 1273: Unknown collation: 'utf8mb4_0900_ai_ci'`）。圧縮とは関係なく、README の「Compatibility」の既知の制約で、今回は MariaDB のダンプを MariaDB に復元した。
- 復元の速さ、`gunzip` が流す途中で途切れた（`unexpected end of file` になる）`.sql.gz` を流したときの動きは、確かめていない（19.10）。

### 19.7 出力の形とフラグの案

**ファイルごとの gzip と、1 つのファイルにまとめるアーカイブは別の軸**にする。形式と方言を別のフラグにした 16.6 と同じ考え方で、2 つのフラグを案にする。

| フラグ | 値 | 既定 | 効果 |
| --- | --- | --- | --- |
| `--compress` | `none`、`gzip` | `none`（今と同じ） | 各出力ファイルを gzip にして、名前の末尾に `.gz` を付ける（`<db>.10-data.t.sql.gz`）。出力は今までどおりディレクトリ。`--rows-per-file` の番号、辞書順の規則は変えない。**`docker-entrypoint-initdb.d` にそのまま置ける**（19.6） |
| `--archive` | `none`、`tar` | `none`（今と同じ） | 出力を 1 つの tar にまとめる。`-o` は**そのファイルのパス**になる。中のファイル名は今のファイル名と同じで、ディレクトリの接頭辞を付けない（展開した先にそのまま `initdb.d` に置ける）。名前の順（バイト順）に並べ、`Mode`（`--file-mode` を指定すれば同じ値、なければ `0644`）、`ModTime`、`Uid` / `Gid` = 0、`Uname` / `Gname` = 空、`Format` を固定する（19.3） |

- **`tar` を先にして、`zip` は後回し**: tar は圧縮なしで、**Go の版をまたいで同じになる**（19.4）。`zip` は、圧縮なし（`Store`）なら版をまたいで同じだが、tar に対して勝る点が、Windows で標準のツールが読めることだけである。要望が出たら足す。
- **`--archive` と `--compress` の同時指定は、最初は使い方のエラーにする**。tar 全体を gzip にした `.tar.gz` は、`git` の delta が効かず（19.5）、MariaDB のイメージが物理バックアップと見なして `initdb.d` で別の処理に入る（19.6）うえ、**復元に使えるファイルの形ではない**。必要なら、`--archive tar` の出力を `gzip -n` に渡す（19.4 の案 D）。
- **`--commit`（B-084）との組み合わせ**: どちらも、`--commit` と同時に指定したら使い方のエラーにする（17 節の「圧縮したファイルは `--commit` の対象にしない」と同じ）。
- **`--format`（B-075。CSV・JSON Lines・Parquet）との関係**: `--compress gzip` は `<db>.10-data.t.jsonl.gz` のように、形式と独立にかけられる。Parquet は内部で圧縮するので、`--format parquet` と `--compress` の同時指定は使い方のエラーにする案。
- **zstd と xz**: MySQL 8.4 のイメージは `*.sql.zst`、`*.sql.xz`（と `.bz2`）を、MariaDB 10.11 は `.zst`、`.xz` を受け付けるが、**標準ライブラリに圧縮器がない**。依存を足すかの判断と、その決定性（版をまたぐか。同じバイナリで 2 回一致するか）の確認が要る。**今回は実験していない**（19.10）。

### 19.8 出力がディレクトリでなくなったときの、古いファイルの削除と失敗時の扱い

README の「Failure handling」の 2 つの段階（一時ファイルに書く → すべて書き終えたら commit で名前を変える）と整合させる。

**(1) `--compress gzip`（出力はディレクトリのまま）**

- **一時ファイルと commit は今のまま**。一時ファイルに gzip のストリームを書き、**書き終えたときに gzip の末尾（CRC と長さ）を書く `Close` を呼んでから** sync し、commit で `*.sql.gz` の名前に変える。`Close` の失敗は書き込みの失敗として扱う（commit 前なので、最終の名前のファイルは変わらない）。**途切れた `.sql.gz` が最終の名前に出ることはない**。
- **古いファイルの削除を、`.sql` と `.sql.gz` の両方に効かせる必要がある**（19.1 の `IsOwned` の変更）。**`IsOwned` が `.sql` だけを見ているので、前回が `.sql` で、今回が `--compress gzip` だと、前回の `.sql` が残る**。`initdb.d` はディレクトリの全ファイルを名前順に実行するので（19.6）、`app.00-schema.sql` と `app.00-schema.sql.gz` の**両方が走り、データが二重に入る**（主キーがあれば重複エラーで起動が失敗するはずだが、これは実験していない。名前の順に流す仕組みは 19.6 のスクリプトによる）。逆（前回が `.sql.gz` で、今回が `.sql`）も同じ。**そのため、データベースのファイルと判定する名前に、`.sql.gz` を足す**。
- **`--compress` を切り替えた最初の実行の動き**: 今回書かなかった前回のファイルは、形式が違っても消える（README の「Re-dumping and removing stale files」と同じ規則）。`*.sql.gz` の `.gz` が付いていない他人のファイルは触らない。
- **`--file-mode` と `--dir-mode`**: 圧縮した最終のファイルに、今と同じように適用する。
- **テスト**: 「展開した内容が、`--compress none` の出力とバイト単位で一致する」ことを、決定性のテストの本体にする。圧縮後のバイト列の一致は、「同じバイナリで 2 回」までをテストにする（版をまたぐ一致は保証しない。19.4 の案 A）。

**(2) `--archive tar`（出力が 1 つのファイル）**

- **commit が名前の変更 1 回になるので、「commit の途中で失敗して、古いファイルと新しいファイルが混ざる」窓が閉じる**。今のディレクトリの出力は、複数の `rename` の間（README の「Failure during the commit」）に混ざりうる。アーカイブは、一時ファイルに全部書いて sync してから、**1 回の `rename` で置き換える**ので、前回のアーカイブは完全なまま残るか、新しいアーカイブに完全に置き換わる。これはディレクトリの出力より**強い保証**になる。
- **tar はヘッダーに先にサイズが要るので、表ごとのファイルは先に一時ファイルに書く**（サイズが書き終えるまで分からない。`--jobs` の複数の表が同時に書くので、tar への書き込みは commit のときに、名前の順で行う）。**必要なディスクは、一時のファイル（1 回分）+ 作っているアーカイブ（1 回分）+ 古いアーカイブ**になる（ディレクトリの出力は、新旧の 2 回分）。一時のファイルは、tar に入れたら消せる。
- **「古いファイルの削除」は不要になる**: 出力は 1 つのファイルで、名前の変更で前回を置き換える。**ただし、`-o` が既にあるディレクトリのとき**（前回が `--archive` なしのディレクトリの出力）、または `--archive` なしで `-o` が通常のファイルのときは、**何も読む前に使い方のエラーにする**（README の「Failure before anything is read」と同じ。**ディレクトリを消して置き換えない**）。
- **一時ファイルの置き場と掃除**: 一時ファイルはアーカイブのファイルと同じファイルシステム（`rename` が横切らない）に置く。今の掃除（`sweepTemps`）は、出力ディレクトリの `.mysqldance-*.tmp` を全部消す。**アーカイブの置き場（例: `/backups`）は他のダンプと共用されうる**ので、**同じ掃除をすると、別のアーカイブを書いている別の実行の一時ファイルを消す**。**一時ファイルの名前にアーカイブの名前を含めるか、アーカイブごとの一時のディレクトリ（アーカイブの隣）を使い、掃除の対象をそのアーカイブのものだけにする**。
- **ロック**: 今の `.mysqldance.lock` は出力ディレクトリに置く（README の「Failure handling」の最後）。アーカイブの置き場を共用すると、別のアーカイブへの書き込みを不必要に拒否する。**アーカイブごとのロックファイル（`<アーカイブのパス>.lock` など。`*.tar` でない名前）にする**案。
- 実行が `SIGKILL` で止まったときの扱いは同じ（一時ファイルが残り、次の実行が掃除する）。**最終のアーカイブは、途切れた形では現れない**。

**(3) `README` への影響**

実装するときは、README の「Failure handling」の次の点を更新する（このブランチでは変えていない）: 一時ファイルと commit の説明に「アーカイブでは `rename` が 1 回」、ロックの置き場、`--compress` を切り替えたときの古いファイルの削除、`/docker-entrypoint-initdb.d` にアーカイブを置かない注意（19.6）。

### 19.9 他の項目への影響と、積む項目

- **B-084（`--commit`、17 節）**: 圧縮とアーカイブは `--commit` と同時に指定できない（19.7）。17 節の記述と、19.5 の実測が合っている。
- **B-075（ファイル形式、16 節）**: `--compress gzip` は形式と独立（19.7）。
- **B-083（差分の要約、15 節）**: 圧縮した出力の要約は、展開した内容で行う。**圧縮したバイト列のハッシュを比べると、Go の版で差分が出る**（19.4）ので、要約は展開した内容で作る。B-263 で実装した: `.gz` は gzip で展開して比べ、`.gz` のファイルと非圧縮の同じ名前のファイルは同じ単位にするので、`--compress gzip --summary` の件数は非圧縮と同じで、圧縮方式を切り替えた直後も同じ。B-297 で、単位のキーを DB 部と表部のエスケープ済みの名前全体の SHA-256 の先頭 16 桁に揃えたので、`.gz` の 3 バイトや分割番号で名前の短縮が変わっても `removed` と `added` に分かれない（前回側に両方の綴りがあるときはまとめて全部読み、表示する表名は今回の綴り、今回に無ければ前回の綴り。別の名前と case-safe の違いは別の単位のまま）。展開できない `.gz` はダンプを失敗させず `unparsed`（`unread`、`exact` は false、件数は 0）として報告する。
- **積む項目**: 実装は別の項目に積んだ。**`--compress gzip`（`FileWriter` の変更、`IsOwned`、`README`、統合テストで MySQL 8.4 と MariaDB に `*.sql.gz` を復元）**と、**`--archive tar`（段階の変更、ロックと一時ファイルの置き場、`README`）**の 2 項目（B-160 と B-161）。B-160 の `--summary` の扱いは B-263 で実装した。

### 19.10 確認していないこと

- **Go 1.22〜1.25 と、1.26.x の他のパッチ版、1.27.0**。確かめたのは 1.21.13、1.26.0、1.27.1 だけで、**どの版で `compress/flate` の出力が変わったか、原因は調べていない**。
- **zstd、xz、bzip2 の出力**（標準ライブラリに圧縮器がない）と、MySQL 8.4 の `*.sql.zst`、`*.sql.xz`、`*.sql.bz2`、MariaDB の `*.sql.zst`、`*.sql.xz` の復元。entrypoint の記述を読んだだけである。
- **外部の `gzip` や `pigz` の決定性と、版による差**（`OS` バイトが Go と違うことだけ確認した）。
- **tar と zip の長い名前、非 ASCII の名前**（ファイル名は最大 255 バイトで、`ustar` の 100 バイトを超える名前の PAX の拡張ヘッダー、zip の UTF-8 の印）。今回の実験のファイル名は短い ASCII だけである。
- **zip の `Modified` を 1980 年より前にしたとき**、zip64（4 GiB 超、65,535 ファイル超）、tar の 8 GiB 超のファイル。
- **Windows と macOS** での tar と zip の出力（`FileInfoHeader` を使わず、全部の項目を固定したので、OS に依存しないはずだが、確かめていない）。
- **途切れた `.sql.gz`** を `initdb.d` に置いたときの entrypoint の動き（`set -eo pipefail` で `gunzip` の失敗が伝わるか、途中までの文が実行されるか）。
- **大きいデータ**（数 GB）での圧縮の速さとメモリ、`--jobs` を上げたときの CPU の使い方。実験は 4 MiB のダンプである。
- **MySQL 8.0、5.7、5.6、MariaDB 11.4** への `*.sql.gz` の復元（8.4 と MariaDB 10.11 だけ）。
- **`gzip --rsyncable` のような、差分向けの圧縮**の効果（Go の標準ライブラリにない）。
- **変更が複数あるときの Git の増分**（1 つの値の変更だけ）と、`git gc` の前（loose object）の大きさ。

### 19.11 `--compress gzip` の復元の確認（B-160）

確認日: 2026-12-08。B-160 の実装のバイナリ（`--compress gzip --rows-per-file 400`）で、`users` と `orders`（各 1,000 行。日本語・改行・引用符、`BLOB`、`NULL`、`DATETIME(6)`、`BIGINT UNSIGNED`、`DECIMAL(20,4)`）、ビュー 1 つ、トリガー 1 つのデータベースを出力し、13 個の `*.sql.gz` を `docker cp` で新しいコンテナの `/docker-entrypoint-initdb.d` に置いて起動した。**`mysql:8.4` と `mariadb:10.11` の両方で、`CHECKSUM TABLE` と行数（ビューを含む）が元と一致した**（それぞれ同じイメージから出力して同じイメージに復元）。entrypoint を通さない形（コンテナ内の `gunzip -c` をクライアントに流す）は、統合テスト `TestGzipDumpRestores` が MySQL 8.0 / 8.4 と MariaDB 10.11 / 11.4 で確かめる。

## 20. スキャンの検出ルール（gitleaks 互換の TOML、B-176）

`internal/scan` は、マスク漏れを探す `scan` の検出ルールを読み、1 つのセルの値に当てる。CLI への配線は B-177。

### 20.1 読むキー

標準の `gitleaks.toml`（`internal/scan/gitleaks/gitleaks.toml`。リポジトリには置かず、`task fetch:gitleaks-config` が gitleaks v8.30.1 のタグから取得し、SHA-256 を確かめる。`task test` は事前に自動で実行する。20.7）と、betterleaks の既定設定（`internal/scan/betterleaks/betterleaks.toml`。`task fetch:betterleaks-config` が v2.0.3 のタグから取得し、SHA-256 を確かめる。20.8）が使うキーと、gitleaks が読む旧形式に合わせた。

| 場所 | キー | 扱い |
| --- | --- | --- |
| 最上位 | `title`、`minVersion` | 読んで捨てる |
| 最上位 | `[allowlist]`（旧形式）、`[[allowlists]]` | 全体の許可リスト |
| 最上位 | `filter` | 一致ごとに評価し、真ならその検出を捨てる Expr の式。`betterleaks_default` タグつきのビルドだけ（20.8.8） |
| 最上位 | `prefilter` | 対応しない（betterleaks の既定設定では読んで捨てる。利用者のファイルではエラー。20.8.2） |
| 最上位 | `[[rules]]` | 検出ルール |
| 最上位 | `[extend]` の `useBuiltin`、`disabledRules` | 組み込みのルール集を足す、ルールを外す（20.5） |
| 最上位 | `[extend]` の `useDefault`（真偽値） | `true` で gitleaks の標準ルール集を足す。`gitleaks_default` タグつきのビルドだけ（20.7） |
| 最上位 | `[extend]` の `useBetterleaks`（真偽値） | `true` で betterleaks の既定ルール集を足す。`betterleaks_default` タグつきのビルドだけ（20.8.8） |
| ルール | `id`（必須、重複はエラー） | ルールの名前。報告に使う |
| ルール | `regex`、`path`、`keywords`、`entropy`、`secretGroup` | 検出の条件 |
| ルール | `filter` | 最上位の `filter` と同じく、そのルールの一致ごとに評価する（20.8.8） |
| ルール | `validate`（`luhn`、`my_number`。gitleaks のキーではない） | 正規表現が見つけた秘密の値が検査を通ったときだけ検出とする（20.5）。betterleaks の既定設定では Expr の式で、読んで捨てる（20.8.3） |
| ルール | `confidence`、`analyze`、`revoke` | betterleaks の既定設定でだけ読み捨てる（20.8.8）。利用者のファイルではエラー |
| ルール | `components`、`specificity`、`skipReport`、`valueGroup` | betterleaks の既定設定でだけ扱う（B-298。20.8.9）。利用者のファイルではエラー |
| ルール | `[rules.allowlist]`（旧形式）、`[[rules.allowlists]]` | ルールごとの許可リスト |
| ルール | `description`、`tags` | 読んで捨てる |
| 許可リスト | `regexes`、`regexTarget`（`secret`、`match`、`line`）、`stopwords`、`paths`、`condition`（`OR`、`AND`） | 検出の除外 |
| 許可リスト | `description` | 読んで捨てる |

上の表に無いキーは、キー名を添えてエラーにする。**読まずに捨てると検出が弱くなる**ため（例: `commits`、`targetRules`、複合ルールの `[[rules.required]]`）。`[extend]` の `path`（別のファイルを読む）は対応せず、エラーにする（`useBuiltin` と `disabledRules` は B-180、`useDefault` は B-204、`useBetterleaks` は B-293 で読む。20.5、20.7、20.8.8）。`commits` と `required` は読んで捨てると、`condition = "AND"` の許可リストが通りやすくなるなど、検出を弱める向きに効く。

### 20.2 当てはめの意味（gitleaks に合わせた点と、変えた点）

- `path` に当てる文字列は `DB.TABLE.COLUMN`。`regex` と `path` が両方あれば両方に一致したときだけ、`path` だけなら `path` に一致したときだけ検出する（範囲は値の全体）。
- `keywords` は、値を小文字にしたときの部分一致の前処理。1 つも含まれなければ、そのルールは試さない。
- `secretGroup` があればそのグループを、なければ最初の空でないグループを、グループがなければ一致の全体を、秘密の値とする。`entropy` は秘密の値に当て、**閾値以下**を除外する（`entropy = 0` は検査なし）。
- 許可リストは、ルールのもの、全体のものの順に見て、1 つでも許可すれば検出から外す。`condition` が `OR`（既定）なら、書かれた条件の 1 つが成り立てばよく、`AND` なら全部が成り立つこと。`stopwords` は秘密の値に、大文字小文字を区別せず部分一致で当てる。`regexTarget = "line"`（B-206 で変更）は、一致ごとに「行」を作って当てる。行は、**一致の全体**の開始位置を含む行から、一致の最後のバイトを含む行まで（`\n` で区切る。`\r` は取り除かない。複数行にまたがる一致は、その全ての行）。gitleaks の「行」と同じ意味で、複数行のセルで別の行に当たった許可が、本物の検出を消さない。末尾が `\n` の一致は、その `\n` で終わる行に属し、次の行は含めない。`regex` を持たない（`path` だけの）ルールは、値の全体を行とする。単一行のセルでは値の全体と同じ。
- 選んだグループが一致に加わらなかった、または空のときは、検出を落とさず、一致の全体を秘密の値とする（検出を黙って落とさないため。gitleaks の挙動と同じかは確かめていない）。一致の全体も空なら検出にしない。
- Shannon エントロピーは gitleaks と同じ式（ルーンごとの頻度を、バイト長で割る）。浮動小数点の和は、出現数の小さい順に足す。マップの反復順で和の丸めが変わり、閾値ちょうどの値が実行ごとに変わるのを防ぐため（決定性）。

**`paths` の扱いと、標準ルール集の取り込みの方針（B-206）**:

- 利用者が書く設定では、`paths` は `DB.TABLE.COLUMN` に当たる正規表現のまま。gitleaks の標準の `[allowlist]` の `\.(?:docx?|xlsx?|pdf|bin|…|exe|…)$`、`go\.(?:mod|sum|…)$` のような、ファイル向けの正規表現をそのまま持ち込むと、列名が `bin`・`pdf`・`doc`・`exe` の列や、`go` で終わる表の `sum` の列に当たり、全てのルールの検出を弱める。ファイル向けの `paths` を DB 向けに書き直さずに使わない。
- B-204 が標準ルール集（`[extend] useDefault = true`）を取り込むときは、`paths` を持つ許可リストを次のように扱う。条件が `OR` なら `paths` だけを捨てる（残る条件が無ければ許可リストごと捨てる）。`AND` なら許可リストごと捨てる。`paths` を捨てるのは許可が減る向き（検出が増える向き）で安全。`AND` の許可リストを `paths` なしで残すと許可が広がるので残さない。

### 20.3 報告に載せるもの

検出は、ルールの `id` と、秘密の値の位置（バイトのオフセット）・長さだけを返す。**一致した文字列は返さない**。報告やログに機密を載せないため。

### 20.4 確認していないこと

- gitleaks 本体との検出結果の突き合わせ（同じ入力で同じ検出になるか）。式と規則を読んで合わせたが、gitleaks の実行では確かめていない。
- 標準の `gitleaks.toml` の全ルールの正規表現を、RE2 で実際に当てた結果（読み込めることだけを確かめた）。

### 20.5 組み込みのルール集と `validate`（B-180）

**検出は目安であり、漏れがないことの保証にならない。** 組み込みの正規表現は、知らない書き方の値を見逃し、個人情報でないものに当たることもある（IPv4 は、バージョン番号の `1.2.3.4` にも当たる）。何も検出されないことは、個人情報が無いことを意味しない。この注意は `pii.toml` の冒頭にも書いてある。`scan` のフラグと一緒に README へ書くのは B-177。

- **形**: `internal/scan/builtin/*.toml` を `go:embed` で取り込む。gitleaks 互換の TOML で、設定の `[extend]` に `useBuiltin = ["pii"]`（名前の配列）と `disabledRules = ["pii-ipv4"]`（ルールの `id`）を書いて使う。組み込みのルールが先に並び（`useBuiltin` の順、ファイルの順）、利用者の `[[rules]]` が続く。利用者のルールが組み込みと同じ `id` なら、組み込みのルールを置き換える。同じ名前を 2 回書いても 1 回と同じ。`useBuiltin` の知らない名前と、どのルールにも無い `disabledRules` の `id`（組み込みのものも利用者のものも数える）は、名前を添えてエラー。外した結果ルールが 0 件になる設定もエラー。組み込みのファイルは `[extend]` を書けない。設定を渡さないときの既定は B-177 で決める。B-181 の `pii-columns` も同じ仕組みに乗る。
- **`validate`**: ルールのキー。正規表現が一致した秘密の値（`secretGroup` が選んだ値）に検査を当て、通ったときだけ検出とする。名前は `luhn` と `my_number`。知らない名前と、`regex` の無いルールの `validate` は、ルールの `id` を添えてエラー。gitleaks はこのキーを知らず、無視する。そのため gitleaks で読むと検出が増える（偽陽性が増える）向きにしか効かない。
  - `luhn`: 空白とハイフンを除いた数字（それ以外の文字があれば不通過）に Luhn のチェック（右から 2 桁おきに 2 倍し、9 を超えたら 9 を引き、和が 10 の倍数）。
  - `my_number`: 空白を除いた 12 桁の数字（ハイフンは不通過）。最後の桁が検査数字。前の 11 桁を右から数えて n 桁目に、n が 1〜6 なら n+1、7〜11 なら n−5 を掛けた和を 11 で割った余りを r とする。r が 0 か 1 なら検査数字は 0、それ以外なら 11−r。**確定した仕様の文は「7〜11 桁目に 1〜6」とあったが、掛ける数は 2〜6（n−5）である**（法令の定めに合わせた。5 桁に 6 つの数は対応しない）。例: `12345678901x` は和が 212、余りが 3 なので `x` は 8。
- **ルール**（`internal/scan/builtin/pii.toml`）:

| `id` | 検出するもの | 検出しないもの |
| --- | --- | --- |
| `pii-email` | `ローカル部@ドメイン`（ドメインに `.` を含む） | `user@localhost`、`@handle` |
| `pii-phone-jp` | ハイフン区切りの国内の電話番号（`0X-XXXX-XXXX`、`0XX-XXX(X)-XXXX`、`0XXX-XX-XXXX`、`0XXXX-X-XXXX`、`0120-XXX-XXX`）。前後が数字・ハイフンでないとき | ハイフンの無い 10〜11 桁（ID と区別できない）、日付の一部 |
| `pii-phone-intl` | `+` と 7〜15 桁（空白・ハイフンの区切り可） | `+1` のような短いもの、前に英数字・`+` が付くもの |
| `pii-postal-jp` | `NNN-NNNN`（前の `〒` は境界として働く）。前後が数字・ハイフンでないとき | ハイフンの無い 7 桁 |
| `pii-credit-card` | 13〜19 桁（空白・ハイフン区切り可）で Luhn に通るもの。前後が数字でないとき | Luhn に通らないもの、長い数字列の一部 |
| `pii-my-number` | 12 桁（4-4-4 の空白区切り可）で `my_number` に通るもの。前後が数字でないとき | 検査数字が合わないもの、長い数字列の一部 |
| `pii-ipv4` | 各部が 0〜255 の 4 つ組（先頭 0 の `01` は不可） | 5 つ組の一部、`256.1.1.1`。バージョン番号 `1.2.3.4` には**当たる**（許可リストは持たない。外すなら `disabledRules`） |
| `pii-ipv6` | 8 グループの完全形と、`::` を含む省略形 | `12:34:56` のような時刻、`::` だけ（コードに多い） |

正規表現は RE2 で、先読みが無い。そのため、前後の境界は「数字でない文字（か値の端）」を捕捉グループで表し、`secretGroup` で本体だけを秘密の値とする。この形の結果として、次の取りこぼしと誤検出がある（目安であることの例）。

- **続く値との境界（B-210）。** `secretGroup` を持つルールは、次の探索を前の一致の終わりでなく、秘密の値の終わりから再開する。そのため、後ろの境界の 1 文字は次の値の前の境界になり、1 文字の区切りで隣り合う値（`03-1234-5678/03-1234-5679`、`〒100-0001 〒100-0002`、`1.2.3.4,5.6.7.8`）は、どれも見つかる。再開位置は文字列の始まりに見えるので、前を見る表明（`^`、`\b`）を持つ正規表現では、再開位置から前の文字を取らずに始まる一致は採らず、1 文字進める。`secretGroup` の無いルールは、今までどおり一致の終わりから再開する。
- **続く数字（B-210）。** `validate` を持つルールで、一致した全体が検査に通らないとき、末尾を 1 文字ずつ削った候補を、正規表現の秘密の値が持つ最小の数字の数（`pii-credit-card` は 13、`pii-my-number` は 12）まで試し、最初に通ったもの（最長）を秘密の値にして、その終わりから探索を再開する。区切りの空白・`-` で終わる候補は、その前の数字で終わる候補にする。候補の次が数字なら（長い数字列の一部になる）採らない。カード番号の後に空白と数字が続く（`4111111111111111 123`）ときも、有効な 16 桁は見つかり、Luhn に通らない 16 桁（`4111111111111112 123`）は見つからない。この再試行は、一致の中の後ろを削るだけなので、先頭の数字が続く別の値に引きずられる場合（`123 4111111111111111`）は、先頭から取った全体も、削った候補も通らず、後ろの値は見つからない。
- **`pii-ipv6` は、16 進数だけの短い `::` の語に当たる**（`a::b`、`Cache::add`）。`::` を含む省略形は文法上、それが正しい IPv6 だからで、`pii-ipv4` と同じく、外すなら `disabledRules`。
- **利用者のルールが組み込みの同じ `id` を置き換えるとき、組み込みのルールは丸ごと捨てる。** `validate`、`keywords`、許可リストは引き継がれない（正規表現だけの `pii-credit-card` は Luhn の検査を持たない）。置き換えたルールは、組み込みの並びでなく、利用者のルールの位置に並ぶので、検出が報告される順序も変わる。どのルールにも許可リストの `paths` は無く、B-206 の取りこぼしの影響を受けない。検出は一致した文字列を返さない（20.3）。

### 20.6 列名から推定する組み込みのルール集（B-181）

**列名からの推定は目安である。** 値からは見つからない氏名・住所・自由記述を、列名の語から当てる。名前が当たらない個人情報の列は見逃し、個人情報でない列に当たることもある（`address` は IP アドレスの列にも当たる）。何も検出されないことは、個人情報が無いことを意味しない。この注意は `pii-columns.toml` の冒頭にも書いてある。

- **形**: `internal/scan/builtin/pii-columns.toml`。名前は `pii-columns`で、`[extend] useBuiltin = ["pii-columns"]` で使い、`disabledRules` で個別に外し、利用者の `[[rules]]` が同じ `id` なら置き換える（20.5 と同じ仕組み）。`pii` と一緒に `useBuiltin = ["pii", "pii-columns"]` と書ける。
- **ルールは `path` だけ**で、`regex`・`keywords`・許可リスト・`validate` を持たない。`Scan` は、`path` が一致して値が空でないセルの全体を、1 件の検出にする（20.2）。NULL と空のセルは検出にならないので、空の列は報告されない。
- **当てる文字列**: `DB.TABLE.COLUMN` のうち、最後の `.` の後（列名）だけを見る。どのパターンも `(?i)` で大文字小文字を区別しない。データベース名や表名が `email` でも、その表の全列には当たらない。`.` を含む列名は、最後の `.` の後しか見ない。
- **語の当て方**:
  - 長くて紛れにくい語は、列名の中の部分一致（`address`、`birth`、`postal`、`firstname` など）。
  - 短い語は、`_` か `-` か列名の端で区切られた 1 つの語としてだけ一致する（`tel`、`user_tel`、`tel_no` は一致し、`hotel`、`total` は一致しない）。キャメルケースの短い語（`userTel`）は区切りが無いので当たらない。
  - 短い語の後ろに数字が続いてもよい（`tel1`、`addr2`）。
  - 日本語の語は部分一致。ただし `メモ` は `メモリ` の一部には当たらない。
  - 長い語は列名のどこにでも当たるので、その語に触れるだけの列（`address_id`、`email_verified`、`comment_count`）も検出になる（却下した指摘 R-207）。
- **ルール**（1 つの列が複数のルールに当たることがある。例: `mail_address` は `pii-column-email` と `pii-column-address`）:

| `id` | 部分一致の語 | 1 つの語として一致する語 |
| --- | --- | --- |
| `pii-column-person-name` | `first_name`、`last_name`、`full_name`、`family_name`、`given_name`（`_` `-` は省略可。`firstname`）、`surname`、`furigana`、`氏名`、`姓名`、`名前`、`フリガナ`、`ふりがな` | `kana` |
| `pii-column-email` | `email`（`e_mail`、`e-mail`）、`メール` | `mail` |
| `pii-column-phone` | `telephone`、`cellphone`、`電話`、`携帯` | `tel`、`phone`、`mobile`、`fax` |
| `pii-column-address` | `address`、`住所`、`番地` | `addr`、`street`（`addr1` のように数字が続く `addr` も） |
| `pii-column-postal` | `postal`、`postcode`（`post_code`）、`zipcode`、`郵便` | `zip` |
| `pii-column-birth` | `birth`、`生年月日`、`誕生日` | `dob` |
| `pii-column-gov-id` | `my_number`（`mynumber`）、`passport`、`マイナンバー`、`旅券`、`パスポート` | `ssn`、`card_number`、`card_no`（`cardnumber`） |
| `pii-column-freetext` | `備考`、`メモ`、`コメント` | `comment`、`comments`、`note`、`notes`、`memo`、`remark`、`remarks` |
| `pii-column-name-generic` | （なし） | 列名がちょうど `name` |

- **`description` と `body` は入れない**。商品説明や本文で誤検出が多いため。必要なら利用者のルールで足す。
- **`pii-column-name-generic` は `pii-column-person-name` と別のルール**にした。`products.name` のような誤検出が多く、`disabledRules` で外しやすくするため。`product_name`、`table_name` はどのルールにも当たらない。
- **範囲外**: パスワード・トークンなどの秘密の列名は、個人情報の推定でないので含めない。
- **確認したこと**: ルールごとに、一致する列名と一致しない列名の表のテスト（`internal/scan/builtin_columns_test.go`）。全ルールが `Parse` で読め、`regex` を持たないこと。

### 20.7 標準ルール集の取り込み（`[extend] useDefault`、B-204）

`[extend] useDefault = true` は、gitleaks の標準 `config/gitleaks.toml`（v8.30.1）のルールと全体の許可リストを足す。`false` は何も足さない。設定を渡さない `scan` は今まで通り組み込みの `pii` だけで、標準ルールは `useDefault = true` を書いた設定のときだけ効く。

- **取り込み方**: ファイルはリポジトリに置かず、`scripts/fetch-gitleaks-config.sh`（`task fetch:gitleaks-config`）が `internal/scan/gitleaks/gitleaks.toml` へ取得する。版（`GITLEAKS_VERSION`）と SHA-256（`GITLEAKS_SHA256`）は `Taskfile.yml` に固定し、一致しなければ取得したファイルを捨ててエラーにする。スクリプトは task なしでも動く（CI と GoReleaser の `before` フックが呼ぶので、同じ 2 行を `Taskfile.yml` から読む）。
- **ビルドタグ `gitleaks_default`**: このタグのときだけ `go:embed` で取り込む（`default_on.go`）。タグなしのビルド（`go build ./cmd/mysqldance`、`go install`）は何も取得せずに通り、そのビルドで `useDefault = true` を書くと、キー名とタグ名を含むエラーになる（`default_off.go`）。`task build`、`task install`、GoReleaser（`flags`）、コンテナ、リリースはタグを付ける。`task test` と CI は、タグなしとタグつきの両方で単体テストを通し、`task lint` も両方で通す。
- **優先**: 利用者のルール > 組み込み（`pii` など）> 標準。同じ `id` は強いほうが弱いほうを置き換え、置き換えたルールは強いほうの位置に並ぶ（標準のルールが先、組み込み、利用者のルールの順）。`disabledRules` は標準のルールの `id` も指せる。標準の全体の許可リストは、標準のルールだけに付け（取り込むときに各ルールの許可リストへ移し、設定の全体の許可リストにはしない）、組み込みと利用者のルールには当てない。標準の全体の許可リストの `(?i)^true|false|null$` は、`false` を含む秘密を全て許可する書き方で、全体に当てると `falsetto@example.com` のような `pii` の検出を消すため（gitleaks の `useDefault` との違い）。`useBuiltin` と併記できる。
- **許可リストの `paths`**: 20.2 末尾の方針（B-206）で取り込む。`paths` を持つ許可リストは、`OR` なら `paths` だけを捨て（残る条件が無ければ許可リストごと）、`AND` なら許可リストごと捨てる。ファイル向けの `\.(?:pdf|bin|exe)$` や `go\.(?:mod|sum)$` が、同名の列を全てのルールの対象から外すのを防ぐ。
- **ルールの `path`**: 標準ルールの `path`（`\.php$`、`\.ya?ml$`、`\.(?:tf|hcl)$`、`nuget\.config$`）もファイル名なので、`DB.TABLE.COLUMN` に当てると、そのルールは列名が `.php` で終わらない限り発火しない。`path` を捨てて、正規表現を全ての列に当てる（検出が増える向き）。`path` だけで正規表現を持たない `pkcs12-file`（ファイルを名前で見つけるルール）は、値から探すものが無いので取り込まない（221 ルール）。
- **キー**: 標準ルール集が使うキーは全て B-176 が読める（`required`・`commits` は使われていない）。版を上げて未対応のキーが現れたら、読み込みがキー名つきのエラーになる（`TestParseDefaultUnsupportedKeyIsAnError`）。
- **ライセンス**: gitleaks は MIT。`THIRD_PARTY_LICENSES` に、取得するファイルと同じ版のライセンス全文を置き、GoReleaser のアーカイブとコンテナ（`/licenses/mysqldance/`）に含める。版を上げるときは、そのタグの `LICENSE` に差し替える。
- **確認していないこと**: 標準ルールの正規表現を RE2 で当てた結果が gitleaks 本体と同じになるか（20.4 と同じ）。

### 20.8 betterleaks の既定設定に対応する案（B-230 の調査）

**結論**: 推奨は **(a) Expr の評価器（`github.com/expr-lang/expr`）を依存に足し、`internal/scan` の中で `filter` を評価する**。ビルドタグつきで取り込み、`tokenRatio` は実装しない（常に偽）。実装は B-293 に積む。この調査ではコードを変えていない。

**対象**: betterleaks `v2.0.3`（commit `bc75d2b1c15aa90276023ec7fd4c61ef5853af76`、2026-12-16）の `config/betterleaks.toml`。905,360 バイト、SHA-256 `6c675adc3afd513c5a2b613d3ad6a20784a823809a2c0bc750d2c05d03c3d6de`。`config.Default()` が読む 506 ルールを数えた: `filter` 458、`validate` 283、`analyze` 86、`revoke` 14、`components` 45、`valueGroup` 4、`skipReport` 52、`path` 7（うち `regex` なしは `pkcs12-file` の 1）、`specificity` 5、最上位の `filter` と `prefilter`。

#### 20.8.1 キーの意味（`v2.0.3` のソースで確かめた）

| キー | 意味 | `internal/scan` との違い |
| --- | --- | --- |
| `prefilter`（最上位） | 入力（ファイル）を、中身を読む前に**捨てる**式（真で捨てる）。`scan.Scanner` は使わず、入力を作る側（`sources`）が適用する | 対応するものが無い。中身は `attributes["path"]` のファイル名の一覧 1 つだけ |
| `filter`（最上位、ルール） | 正規表現の一致ごとに評価し、**真ならその検出を捨てる**。最上位、ルールの順。評価が失敗したら警告して検出を**残す** | 許可リストと同じ向き（捨てる条件） |
| `components` | 別のルールの一致を、`within`（行・桁の窓。省略は入力全体）の中で組にする。`optional` でない部品が 1 つも見つからなければ、**本体の検出を捨てる**。45 ルール、参照 52（`optional` 9、必須を持つルール 36）。参照される 51 ルールは `skipReport`（単独では報告しない）。組にした検出と同じ値の単独の検出は落ちる | B-298 で実装（20.8.9）。`path` は捨てる |
| `confidence` | `low`・`medium`・`high`（`high` 417、`medium` 86、`low` 3）。既定の最小値は未設定で、**何も捨てない**。`filter` の `setConfidence` が書き換える（3 ルール: `generic-api-key`、`generic-password`、`generic-credential-uri`） | 無い。捨てないので、読み捨てても検出は変わらない |
| `valueGroup` | 秘密の値にする捕捉グループ（1 始まり）。0 は最初の空でないグループ、無ければ一致の全体。指定したグループが加わらなければ値は空（4 ルール） | B-298 で betterleaks の既定ルール集だけに実装（20.8.9）。利用者のルールは `secretGroup` のまま（20.2） |
| `specificity` | 位置が重なり、相手の値がこちらの値を含むとき、**値の高いルールが低いルールの検出を消す**。`generic-api-key` -100、`generic-password` -80、`generic-credential-uri` -70、`gitlab-incoming-mail-address-token` -50、`monday-api-token.1` 10、他は 0 | B-298 で実装（20.8.9） |

`filter` で使う関数は、`entropy`（450 ルール）、`tokenRatio`（124）、`matchesAny`（25）、`findMatch`・`setConfidence`・`containsAny`（各 3）、`startsWithAny`（1）と、Expr の組み込み（`len`、`split`、`max`、`min`、`replace`、`fromBase64`、`join`、`lower`、`repeat`、`map`）。変数は、`finding["secret"]`（456）、`finding["match"]`（8）、`attributes["path"]`（6）、`finding["fragment_raw"]`・`finding["match_start_idx"]`（各 5）、`finding["match_end_idx"]`（4）、`finding["match_line_start_idx"]`（2）、`finding["match_line_end_idx"]`・`finding["line"]`（各 1）。

**`filter` の式の種類**（互いに重ならない。合計 458。「許可リストへ」は、式を `||` で分けた各項が、`regexes`・`stopwords`・`paths`・ルールの `entropy` で書けるか）:

| 式の形 | 件数 | 許可リストへ |
| --- | ---: | --- |
| `entropy(secret) < N` か `<= N` だけ | 305 | `entropy`（`<` は閾値ちょうどが違う。非 ASCII の値は下の注） |
| `entropy(…) < N \|\| tokenRatio(secret) >= N` | 122 | `entropy` だけ。`tokenRatio` は書けない |
| `entropy(…) \|\| matchesAny(secret, …)` | 11 | `entropy` と `regexes` |
| `!matchesAny(secret, …) \|\| entropy(…)` | 5 | `entropy` だけ。否定は書けない |
| `entropy(…) \|\| matchesAny(path, …)` | 2 | `entropy` と `paths`（ファイル向けなので捨てる。20.2） |
| `containsAny(secret, …)` だけ | 1 | `stopwords` |
| `matchesAny(match, …) \|\| matchesAny(secret, …)` | 1 | `regexTarget` の違う `regexes` 2 つ |
| `lower(secret) endsWith …` | 1 | そのままは書けない（正規表現への書き換えなら可） |
| `let` を使う複合の式（`generic-*` の 4 つ、base64 の中身を見るものなど） | 10 | 書けない |

式の `entropy` は**バイト**の出現数で計算する。`internal/scan` の `shannonEntropy` は**ルーン**の出現数をバイト長で割るので、非 ASCII の値では結果が違う。(a) の式の `entropy` はバイトの版を作り、今の関数を流用しない。

最上位の `filter` は `matchesAny(secret, …) || containsAny(secret, …)`（全体の許可リストの `regexes` と `stopwords` に写せる）。最上位の `prefilter` は `matchesAny(attributes["path"], …)`（ファイル向け）。

**TOML の外にある検出の性質**（式を評価しても再現しないので、(a) と (b) では別に作る）: 上の `components`・`specificity`・`valueGroup`・`skipReport`、一致の前後の改行の除去、`betterleaks:allow` / `gitleaks:allow` の印のある行の検出を捨てる既定の動作（本ツールでは入れない）、base64 などの復号（CLI の既定は深さ 5。ライブラリの既定は 0。`internal/scan` には無い）。`scan/assignment_guard.go`・`context_guard.go` は、正規表現を当てる前の絞り込みで、検出の条件ではないと読んだ（突き合わせてはいない）。

#### 20.8.2 `path` が DB で意味すること

- ルールの `path`（7）は全てファイル名（`\.ya?ml$` など）で、`DB.TABLE.COLUMN` に当てると発火しない。テストの入力で、ファイル名を `shop.users.note` に変えると、この 7 ルールだけが正例を失った。20.7 と同じく、`path` は捨てて全ての列に当て、`path` だけの `pkcs12-file` は取り込まない。
- `filter` の `attributes["path"]`（6 ルール）もファイル向け。`DB.TABLE.COLUMN` を渡すと、`\.(?:bb|inc)$`（`inc` という列）や、ソースコードの拡張子の一覧（`c`、`go`、`r`、`h` という列）に当たり、検出を捨てる側に働きうる（B-206 と同じ問題）。**式には `path` を渡さない**（`attributes` は空）。利用者の許可リストの `paths` は、今まで通り本ツールの側で当てる。
- `prefilter` は取り込まない。

#### 20.8.3 `validate` / `analyze` / `revoke` の扱い

- **案**: 取り込む betterleaks の既定ファイルに限り、この 3 つのキーを読んで捨てる。評価しないので、秘密は外へ出ない。
- **利用者のファイルでは今まで通りエラー**にする。本ツールの `validate` は検査の名前（`luhn`、`my_number`、20.5）で、betterleaks の `validate`（Expr の式）と同じ名前で別のものになる。Expr の式は「unknown validate」のエラーになる。
- **検出が弱くならない根拠**: `scan` はこの 3 つを読まない（`scan/` で参照するのはテストだけで、コンパイルするのは `filter` だけ。`validate` は検出の後に別の `analyze.Analyzer` が実行し、`revoke` は `revoke` コマンドだけ）。ルールのテストの入力 2507 件で、3 つを消した設定と元の設定の検出（ルール、値、行、桁）は一致した（違い 0）。
- `components` は検出を変える。無視すると、同じ入力で検出が 54 件増え、8 件（`generic-api-key`）が減り、負例への誤検出が 0 から 9 になった（この比較はルールの `path` を残した状態。下の表は `path` を捨てた状態で 5 から 14）。読み捨てるキーにはできない。

#### 20.8.4 3 案の比較

**大きさ**（実測。`go1.26.0`、`CGO_ENABLED=0`、`-tags=gitleaks_default -ldflags="-s -w"`、呼び出しを実際に足した写しでビルド。バイト）:

| 構成 | linux/arm64 | linux/amd64 | arm64 の gzip -9 |
| --- | ---: | ---: | ---: |
| 今 | 8,716,450 | 9,658,530 | 3,483,134 |
| + `expr` | 10,682,530（+1.97 MB） | 11,714,722（+2.06 MB） | 4,130,716 |
| + betterleaks の `config` と `scan` | 15,073,442（+6.36 MB） | 16,191,650（+6.53 MB） | 6,087,766 |

(a) の実測は評価器だけで、設定ファイル（約 0.9 MB）を `go:embed` する分が足される。

| 観点 | (a) Expr を自前で評価 | (b) 許可リストへ写す | (c) betterleaks をライブラリに |
| --- | --- | --- | --- |
| 依存 | `expr`（MIT）1 つ。`go.mod` の他の版は変わらない | 増えない | `config` と `scan` が `expr`・`go-toml`・`regexp2`・`ahocorasick`・`go-version`（**MPL-2.0**）を持ち込み、`x/crypto` を v0.31.0→v0.58.0、`x/text` を v0.21.0→v0.43.0 に上げる。今は無い `net/http` がリンクされる |
| Go の版 | `go 1.26.0` のまま | 同じ | `go 1.26.0` のまま |
| 決定性 | 関数は本ツールが選ぶ。Expr の組み込みの `now()` などは無効にする | 今のまま | 既定の式は時刻・環境を使わない（使う関数は上の一覧）。利用者の式は `now()` を使える。1 つの入力を 1 回の走査にすれば順序は同じ（3 回）。多数の入力を 16 並列の 1 回の走査にすると、集合は同じで順序は毎回違う（10 回） |
| 取りこぼし | `components`・`specificity` などを作り、本体との突き合わせが要る | 正例は失わないが、誤検出が多い（下） | 無い（本体そのもの） |
| `internal/scan` の性質 | 保てる（値を返さない、バイト位置、利用者の許可リストと `paths`、順序） | 保てる | 値を含む構造体が返るので落とす層が要る。秘密の値のバイト位置が直接は取れない（`WithRedaction` の `ValueOffset` を使っても、1556 件のうち 8 件は未設定、3 件はこの計算では値と一致しなかった。原因は調べていない）。利用者のルール（TOML の形式、`paths`、`AND`、`validate`）は別のエンジンになる |

**検出への影響**（`rules/` のルールのテストの入力 2507 件。正例 1292、負例 1022。`path` を捨て、betterleaks のエンジンで設定を書き換えて測った。本ツールのエンジンでの測定ではない）:

| 設定 | 検出 | 正例 | 負例への誤検出 |
| --- | ---: | ---: | ---: |
| 元のまま | 1586 | 1281 | 5 |
| `tokenRatio` の条件を常に偽に | 1609 | 1281 | 8 |
| `components` を無視 | 1632 | 1281 | 14 |
| `specificity` を無視 | 2350 | 1289 | 5 |
| `filter` を許可リストに写せる項だけに | 1802 | 1281 | 166 |
| 上に加えて `components`・`specificity` も無視 | 2645 | 1289 | 182 |

「写せる項だけ」は、`let` を使う式を丸ごと捨てた値で、手で書き換えれば減る余地がある。

**推奨の理由（(a)）**:

- (b) は依存が増えないが、負例への誤検出が 5 から 166 になる。漏れを探す道具として、報告が読めなくなる。
- (c) は本体と同じ検出になるが、バイナリが約 7 割大きくなり、`net/http` と MPL-2.0 の依存が入り、2 つのエンジン（利用者のルールは今のまま）を持つことになる。秘密の値の位置も取れない場合がある。
- (a) は増えるのが約 2 MB と依存 1 つで、値を返さない・位置・`paths`・順序の性質を 1 つのエンジンで保てる。`tokenRatio` は、実装すると `cl100k_base` の表（圧縮で 775,417 バイト）と、入力を分ける正規表現の依存（`regexp2`）が要るが、常に偽でも検出が 23 件（1.5%）増えるだけで、見逃しは増えない。
- (a) の弱点は、`components`・`specificity`・`skipReport`・`valueGroup` を本ツールで作り、版を上げるたびに本体との違いを確かめること。ルールのテストの入力で突き合わせる。知らない関数は Expr のコンパイルのエラーになるので、黙って弱くはならない。知らないキーもエラーにする（20.1）。

#### 20.8.5 通信しないことの確認（(c)）

`config` と `scan`（型のための `sources`、`report`）だけを import した小さなプログラム（リポジトリには入れない）を静的にビルドし、`docker run --network none`（インターフェースは `lo` だけ）で動かした。`config.Default()`、`scan.New`、2507 件の走査が終わり、`validate` を持つルールの検出は 701 件、`Analysis`（検証の結果）は全て空だった。同じ条件の `wget http://1.1.1.1` は `Network unreachable` で失敗した。

ただし、`scan` は式の実行環境のパッケージを通じて `net/http` をリンクする（式が使う `filter` 用の実行環境は HTTP クライアントを持たない）。接続を試みて失敗を握りつぶしていないことは、システムコールの追跡では確かめていない。(a) はこの依存を持たない。

#### 20.8.6 ファイルの取得、版の固定、ライセンス

- (a) は、gitleaks と同じ形（20.7）にする。ファイルはリポジトリに置かず、`scripts/fetch-betterleaks-config.sh` が `v2.0.3` のタグの `config/betterleaks.toml` を取得し、`Taskfile.yml` に固定した SHA-256 を確かめる。`main` は使わない。905,360 バイトを `go:embed` するビルドタグ（例: `betterleaks_default`）を足し、設定では `[extend]` の別のキー（例: `useBetterleaks = true`）で足す。
- betterleaks は MIT（`Copyright (c) 2026 Zachary Rice`）。`THIRD_PARTY_LICENSES` に、取得する版のライセンス全文を置く。`expr` は MIT（`Copyright (c) 2018 Anton Medvedev`）で、これも足す。
- (c) を選ぶ場合は、設定は `config` パッケージに埋め込まれているので、版は `go.mod` / `go.sum` で固定される。持ち込む依存すべてのライセンス表示が要る（`go-version` は MPL-2.0）。

#### 20.8.7 確認していないこと

- (a) の実装と本体との突き合わせは、B-298 で betterleaks のルールテストの入力 2507 件について行った（20.8.9）。上の表は betterleaks のエンジンで設定を削って測ったもの。
- DB のセルの実データでの検出と誤検出、走査の速さ（今のエンジンとの比較を含む）。
- `tokenRatio` が使う `cl100k_base` の表のライセンス（実装しないので調べていない）。
- darwin と windows の大きさ。

#### 20.8.8 実装（B-293）

案 (a) のうち、取得、ビルドタグ、`[extend]` のキーと `filter` の評価までを実装した。`components`・`specificity`・`skipReport`・`valueGroup`、本体との突き合わせ、リリースへの組み込みは B-298。

- **取り込み**: `[extend] useBetterleaks = true` は betterleaks `v2.0.3` の既定設定を足す。ファイルは `scripts/fetch-betterleaks-config.sh`（`task fetch:betterleaks-config`）が `internal/scan/betterleaks/betterleaks.toml` へ取得し、`Taskfile.yml` の `BETTERLEAKS_VERSION` と `BETTERLEAKS_SHA256` を確かめる（SHA-256 の違いと一致の両方を `internal/scan/fetch_betterleaks_test.go` で確かめる）。`path` だけの `pkcs12-file` は取り込まず（`disabledRules` で名指せる）、他のルールの `path` は捨てて全列に当てる（505 ルール）。`prefilter` は読み捨てる。`validate`・`analyze`・`revoke`・`confidence` は評価せず読み捨て、`components`・`specificity`・`skipReport`・`valueGroup` も B-293 の時点では読み捨てた（B-298 で扱う。20.8.9。これらは利用者のファイルではキー名つきのエラー）。`disabledRules` は取り込んだルールの `id` も指せる。未実装だった 4 キーは、20.8.8 の時点では本体と検出が違っていた。
- **ビルドタグ**: 設定と評価器は `betterleaks_default` タグのビルドだけに入る（`betterleaks_on.go` / `betterleaks_off.go`、`filter_on.go` / `filter_off.go`）。タグなしのビルドは `expr` をリンクせず（`go list -deps` で `expr` が無いことを `betterleaks_off_test.go` が確かめる）、`useBetterleaks = true` と利用者の `filter` はタグ名を含むエラーになる。`task test` と `task lint` はタグなし、`gitleaks_default` だけ、`gitleaks_default,betterleaks_default` の 3 つで通す。`task build`・`task install`・GoReleaser・コンテナ・リリースは `gitleaks_default` のまま変えていない。
- **優先順位**: 同じ `id` は強いほうが弱いほうを置き換え、強いほうの位置に並ぶ。低い順に gitleaks 標準（`useDefault`）、betterleaks、組み込みセット（`useBuiltin`）、利用者のルール（20.7 と同じく、標準の並び、betterleaks の並び、組み込みの並び、利用者の並び）。
- **`filter`**: 取り込むルール集の最上位とルールに加え、利用者のファイルの最上位とルールにも書ける。`filter` は一致ごとに評価し、真ならその検出を捨てる（利用者の許可リスト・ルールの許可リストの前に見る）。betterleaks の最上位の `filter` は設定全体の `filter` になり、組み込みと利用者のルールを含む全ルールの検出に効く。利用者の最上位の `filter` も全ルールに効く。コンパイルの失敗は読み込み時のエラー、評価の失敗は検出を残して `WARN` を出す。警告はルールの `id` と `filter` の種類だけを持ち、値も、値を含みうる評価器のエラーも出さない（`Config.WithLogger` で受け取り、`scanrun` は実行のロガーを渡す）。`tokenRatio` は取り込むルール集では束縛して常に 0 を返し（`>= 2.5` の条件は偽）、利用者のファイルでは束縛しないのでコンパイルエラーになる。有効にする Expr の組み込みは 20.8 の一覧（`len`、`split`、`max`、`min`、`replace`、`fromBase64`、`join`、`lower`、`repeat`、`map`）だけで、`now`・`date`・`env` などは無効。`entropy` はバイト単位（`filterEntropy`）で、ルールの `entropy` の `shannonEntropy` は流用しない。`attributes` は空、`finding` は `secret`・`match`・`line`・`rule_id`・`description`・`confidence`・`context`・`captures`・`entropy`・`fragment_raw`・`match_start_idx`・`match_end_idx`・`match_line_start_idx`・`match_line_end_idx` を持つ（20.8.1 の一覧に加え、固定の形を揃えた）。`prefilter` は利用者のファイルでも今まで通りエラー。
- **残る違い（B-293 の時点）**: `components`・`specificity`・`skipReport`・`valueGroup` は未実装、`valueGroup` のルール（4 件）は 20.2 の捕捉グループの選び方のまま、`validate` / `analyze` / `revoke` は評価しない、base64 などの復号と allow 印は扱わない、`prefilter` と `path` だけのルールは取り込まない。README の「The betterleaks rules (experimental)」に書いた。

#### 20.8.9 実装（B-298）

betterleaks の既定ルール集の `components`・`specificity`・`skipReport`・`valueGroup` を実装し、betterleaks `v2.0.3` の本体とそのルールテストの入力 2507 件で突き合わせた。利用者のファイルではこの 4 キーは引き続きキー名つきのエラーで、タグなしのビルドの動きも変わらない。リリースへの組み込みは B-305 のまま。

- **`valueGroup`**: 1 始まりの捕捉グループを秘密の値にする。0 か未指定は最初の空でないグループ、無ければ一致の全体。指定したグループが一致に加わらなければ値は空で、検出は残す。betterleaks の既定ルール集では、一致の全体の前後の `\n` をトリムし、`filter` の `finding["match"]` にもそのトリムした一致を渡す（`internal/scan/scan.go` の `rawForMatch`）。利用者のルールの `secretGroup` と 20.2 の挙動は変えない。
- **`skipReport`**: そのルールの一致は単独では報告せず、部品としてだけ評価する。`components` の部品のルールは、そのルール自身の `components` をさらに展開しない（本体と同じ）。
- **`components`**: `within` は本体と同じ行・桁の文法（`L`/`C`、`+`/`-`、`,` 区切り、省略で入力全体。`5L` は前後 4 行ずつ、単独の数字は桁）。`optional` でない部品が窓の中に 1 つも無ければ本体の検出を捨て、`optional` の部品はあれば組にする。組に使った部品と同じルール・位置・値の単独の検出は落とす。部品の `filter` と許可リストも本体と同じく当てる。
- **`specificity`**: 位置が重なり、こちらの秘密の値が相手の秘密の値を含み、specificity が高いほうが低いほうの検出を消す（本体と、本体の部品の両方から）。同じ specificity では消さない。取り込んだ設定では specificity の高い順に走査し、結果の並びはルールの並び（ファイル順）に戻す。
- **テスト入力の取得**: `scripts/fetch-betterleaks-rules.sh`（`task fetch:betterleaks-rules`）が betterleaks `v2.0.3` のソース tarball を `Taskfile.yml` に固定した `BETTERLEAKS_RULES_SHA256` で確かめて展開し、`rules/` の `rulebuilder` のテスト入力（2507 件、属性を含む）を `internal/scan/betterleaks/tests.json` へ書き出す。SHA-256 の違い・一致と、別の版を SHA-256 なしで指定したときの失敗を `internal/scan/fetch_betterleaks_rules_test.go` で確かめる。
- **期待値ファイル**: `scripts/gen-betterleaks-expectations.py` が、固定した版の betterleaks 本体（`betterleaks fs`）に、既定設定から取り込みで落とす `path` と `prefilter` を除き（`path` だけのルールも除く）、復号と allow 印を切った設定（`--max-decode-depth=0`、`--no-allow-signatures`）で上の入力を走査させ、その結果（入力のテストごとのルール ID と秘密の値の SHA-256。値そのものはファイルに置かない）を `internal/scan/betterleaks/expected.json` に書く。版と生成手順はスクリプトとファイルに書いてあり、ファイルはコミットしてある。betterleaks の実体は `betterleaks v2.0.3` で、版が違えばスクリプトは失敗する。
- **突き合わせ**: `internal/scan/betterleaks_compare_test.go`（`betterleaks_default` タグつき）が、取得した入力に `useBetterleaks = true` の設定を当てた結果を期待値ファイルと比べる。順序に依らない「ルール ID と秘密の値」の集合で比べ、betterleaks のバイナリなしで `task check` の中で動く。違いは理由付きの既知の一覧（`knownBetterleaksDiffs`）にあるものだけ許し、一覧にない違いと、もう起きない一覧の項目はテストを失敗させる。
- **残る違い**: `tokenRatio` は取り込むルール集で常に 0 のため、`tokenRatio(...) >= 2.5` を含む `filter` が betterleaks 本体では捨てる 23 件の一致を `mysqldance` は残す（上の一覧に 1 件ずつ理由付きで挙げた。20.8.4 の表の 23 件と同じ）。`validate` / `analyze` / `revoke` は評価しない、base64 などの復号と allow 印は扱わない、`prefilter` と `path` だけのルールは取り込まない、`path` 属性は `filter` に渡さない。README の「The betterleaks rules (experimental)」に書いた。

## 21. PostgreSQL 向けのビューの静的検査の方針（B-115）

確認日: 2026-11-29。コードは変えていない。11 節の B-064（PostgreSQL 向けのビュー）の続きで、**「式の型を推論せず、形ごとに検査を足す」と決めた**ことと、その根拠の実機の結果を書く。形ごとの実装は B-217 / B-218 / B-219 / B-220。

### 21.1 確かめ方

- サーバー: PostgreSQL 14.25 / 15.20 / 16.16 / 17.12 / 18.7（公式イメージ `postgres:14` 〜 `postgres:18`）、MySQL 8.4.13（`mysql:8.4`）。
- 表（PostgreSQL 側。MySQL 側は同じ列を `int` / `tinyint(1)` / `text` で作り、`t.gen` だけ `int generated always as (a+1) virtual`、PostgreSQL 側には出力されないので無い）:

  ```sql
  create table "t"   ("id" int primary key, "a" int, "b" int, "name" text, "flag" boolean);
  create table "u"   ("id" int primary key, "t_id" int, "a" int, "flag" int, "ok" boolean, "gen" int);
  create table "two" ("a" int, "b" int, "x" int, primary key ("a", "b"));
  create table "uq"  ("id" int not null unique, "x" int);
  create view  "v_flag" as select "t"."id" as "id", "t"."flag" as "active" from "t";
  ```

  `t.flag` は `TINYINT(1)` から来る boolean 列、`u.flag` は同じ名前の整数列、`u.gen` は `t.gen`（生成列）と同じ名前の普通の列、`v_flag.active` は boolean 列をそのまま出すビューの列。
- 形ごとの本文は、MySQL 8.4 が `sql_mode = ''`（`ONLY_FULL_GROUP_BY` なし）で作ったビューの `SHOW CREATE VIEW` の本文（`FROM` の結合の括弧、`CASE` の括弧、`WHERE flag` の `(0 <> flag)` を含む）。それを `convertPostgresView` が出す形（引用符を `"` に、`_utf8mb4` を外す）に直して、`CREATE VIEW` を 5 つの版で流した。70 の形のうち 3 つは MySQL 自身が作れない（21.2）ので除き、**67 の形**を見た。
- 「今の判断」は、同じ本文を `convertPostgresView` に通して得た（拒否か出力か）。
- **結果は 67 の形すべてで、14〜18 の 5 つの版が同じ**（受理か拒否かも、エラーの文言も）。版によって違う形は無かった。PostgreSQL が受理するのは 32、拒否するのは 35。今の判断と PostgreSQL が食い違うのは 37 で、受理されるのに拒否している形が 13、拒否されるのに出力している形が 24。

### 21.2 MySQL について分かったこと（B-217 などの前提を直す）

- **`HAVING` は、`SELECT` 句に出ていない列を読めない**（`Unknown column 't.b' in 'having clause'`。`sql_mode` が空でも同じ）。`HAVING` の列は、`SELECT` 句にそのままある列か、`GROUP BY` の列か、別名だけである。したがって、`GROUP BY` に入っていない列が `HAVING` に出るのは、`SELECT` 句にも同じ列があるときだけで、その列は今の `SELECT` 句の検査がすでに拒否する（h1）。`HAVING` に固有の穴は別のところにある: MySQL は別名の参照を別名のまま（`having (`n` > 1)`）出力し、PostgreSQL は `HAVING` で別名を読めない（h7）。
- **`ORDER BY` は、`GROUP BY` に入っていない列を読める**（MySQL はビューを作れる）。PostgreSQL は拒否する（o1）。
- **`WHERE flag`（boolean 列を条件に使う）は、MySQL が `(0 <> flag)` と出力する**。PostgreSQL は `integer <> boolean` で拒否するので、boolean 列と分かっている限りビューは出力できない（b1。今の検査も拒否する）。別のビュー経由の列（`where (0 <> v_flag.active)`）も同じ形で拒否されるが、今は見つけない（v5）。`CASE WHEN flag THEN ...` の条件は `flag` のまま出力され、PostgreSQL は受理する（c3）。
- 結合は `from (`t` join `u` on(...))` と括弧で包んで出力される。別名つきのテーブルは `` `t` `x` ``。

### 21.3 実機の結果

表の「形」の後ろの記号は、実験の形の通し番号（再現の目安）。エラーの文言は 14〜18 で同じ。

**(1) 拒否が確かで、今も拒否している形（B-064 の拒否の根拠）**

| 形 | PostgreSQL のエラー | 今 |
| --- | --- | --- |
| boolean 列と数の比較（b2 `flag = 1`、b3 `flag <> 0`、b1 `0 <> flag`） | `operator does not exist: boolean = integer` / `boolean <> integer` / `integer <> boolean` | 拒否 |
| boolean 列の算術（n7 `flag + 1`） | `operator does not exist: boolean + integer` | 拒否 |
| 生成列を読む（n4。PostgreSQL 側に列が無い） | `column t.gen does not exist` | 拒否 |
| `SELECT` 句の列が `GROUP BY` に無い（h1、a3、a6 主キーの一部だけ、a7 `UNIQUE` だけ、a9 片方のテーブルの主キーだけ、e5 式に入った列が `GROUP BY` に無い） | `column "x" must appear in the GROUP BY clause or be used in an aggregate function` | 拒否 |

**(2) 受理されるのに、今は拒否している形（13。出力に直す）**

| 形 | 理由（今の拒否の原因） |
| --- | --- |
| a1 別名つきテーブルの主キーでの `GROUP BY`（`from t x group by x.id` で `x.a` を読む）、a2 別名つきの 2 つのテーブル、a10 別名が別のテーブルの名前と同じ | 別名のあるビューでは主キーの免除をしない（B-276 で免除するようにした） |
| e1 `UPPER(t.name)`、e2 `t.a + 1`、e4 `COALESCE(t.a, 0)`、e6 `CASE WHEN t.a > 1 ...`（すべて `group by t.name` / `t.a`）、e8 `UNION` の後ろの枝の `u.a + 1`（`group by u.a`） | `GROUP BY` に同じ文字列が無い式は、グループ化されていない列とみなす（B-219 で解消） |
| n1 整数列 `u.flag + 1`、n2 `u.flag = 1`、n5 別名 `x.flag + 1`（`from u x`）、n6 `SUM(u.flag)`、n3 他のテーブルの生成列と同じ名前の列 `u.gen` | boolean 列・生成列を列名だけで判定する（B-220 で解消。21.6） |

**(3) 拒否されるのに、今は出力している形（24。拒否を足す、または型が要る）**

| 形 | PostgreSQL のエラー | 項目 |
| --- | --- | --- |
| o1 `ORDER BY` が `GROUP BY` に無い列 | `column "t.b" must appear in the GROUP BY clause or be used in an aggregate function` | B-217（拒否するようにした） |
| h7 `HAVING` が別名を読む | `column "n" does not exist` | B-217（拒否するようにした） |
| c1、c2 `CASE` の枝の boolean 列と整数（`then t.flag else 1`、`then 1 else t.flag`） | `CASE types integer and boolean cannot be matched`（順序で `boolean and integer`） | B-218（拒否するようにした） |
| u1、u2、u4、u6 `UNION` の同じ位置の boolean 列と整数（列、リテラル、`u.flag` のように名前が boolean 列と同じ整数列） | `UNION types boolean and integer cannot be matched`（順序で `integer and boolean`） | B-218（拒否するようにした） |
| k1、k3、k4、k5 列同士の比較で boolean 列と整数列（`on t.flag = u.flag`、`where t.flag = t.a`、`t.flag <> u.a`、`u.a = t.flag`） | `operator does not exist: boolean = integer` など | B-218（拒否するようにした） |
| v1、v2、v4、v5 別のビューを通した boolean 列（`v_flag.active = 1`、`+ 1`、`SUM(...)`、`(0 <> v_flag.active)`） | `operator does not exist: boolean = integer`、`boolean + integer`、`function sum(boolean) does not exist`、`integer <> boolean` | B-280（拒否するようにした） |
| x1 `UPPER(整数列)`、x6 `SUBSTR(整数列, 1, 2)`、x2 `text列 + 1`、x5 `text列 = 1`、x9 `text列 = 整数列`、x7 `SUM(text列)`、x3 `整数列 = 'x'`、x4 `COALESCE(整数列, 'x')` | `function upper(integer) does not exist`、`function substr(integer, integer, integer) does not exist`、`operator does not exist: text + integer` / `text = integer`、`function sum(text) does not exist`、`invalid input syntax for type integer: "x"` | なし（型が要る。21.4） |

**(4) 受理されて、今も出力している形（新しい検査が拒否してはいけない形）**: h2 `HAVING` が `GROUP BY` の列、h3 `HAVING` の列が主キーに従属、h4 `HAVING` が集約、o2 `ORDER BY` が `GROUP BY` の列、o3 `ORDER BY` の列が主キーに従属、o4 `ORDER BY` が集約、o5 `ORDER BY` が集約の別名、c3 `CASE WHEN flag`、c4 両方の枝が boolean 列、u3 `UNION ALL` が boolean 列同士、u5 整数列同士、k2 boolean 列同士の比較、v3 ビューの boolean 列を選ぶだけ、a4 別名なしの 2 つのテーブルの主キー、a5 複合主キー全部、a8 `LEFT JOIN` の主キー、e3 `SELECT UPPER(c)` と `GROUP BY UPPER(c)`、e7 `SELECT (a+1)` と `GROUP BY (a+1)`、x8 `整数列 = '1'`（`'1'` は整数に解釈される）。

### 21.4 方針: 型を推論せず、形ごとに検査を足す

- **推論しない理由**: ビューのトークン列（`viewTok`）だけでは、名前の解決も式の型も確かでない。推論器は SQL の文法をかなり読むことになり、1 項目に収まらない。実機の結果（21.3 (3) の x 系）では、型が要る形は、境界が広い（関数の引数の型、リテラルと列の組み合わせ、`CASE` / `UNION` の合流）。
- **判断の規則**:
  1. **拒否する**: 列がどのテーブル（またはビュー）のどの列かを解決でき、PostgreSQL 14〜18 が拒否することを実機で確かめた形。理由つきの警告にして、ビューを出力しない（今の B-064 と同じ）。
  2. **出力して、注意の警告を出す**: boolean 列と分かっていて、相手の型が分からない（関数や式）ときなど、拒否か受理か決められない形。
  3. **出力する**: 受理されることを確かめた形（21.3 (4)）。**新しい検査は、(4) の形を拒否しない**（単体テストに入れる）。
  4. 例外（1 つだけ）: 今の B-064 が列名だけで拒否している形で、列を解決できないとき（派生テーブル、サブクエリの別名）は、拒否のままにする。出力して PostgreSQL が拒否するとリストア全体が止まるので、B-064 が決めた「拒否する側に倒す」を、解決できない所では保つ。解決できたときだけ、受理される形を出力に直す。
- **最後の保証**: PostgreSQL の統合テスト（`task test:integration:postgres`、14〜18）で、出力したビューが実際に作れることを確かめる。B-217 〜 B-220 は、受け入れ条件に、実装した形を 21.3 の表から選んで統合テストに入れることを含める（拒否する形は、生のビューが PostgreSQL に拒否されることも確かめる。PostgreSQL の版が変わったときに根拠が崩れるのに気づくため）。
- **残る穴**: 21.3 (3) の x 系（型が要る形）は、検出せず出力するので、PostgreSQL が復元時に拒否してリストアを止めうる。B-064 から変わらない（11 節）。MySQL が受理して PostgreSQL が受理しない形は、これで尽きるわけではない。

### 21.5 形ごとの判断

| 形 | 判断 | 理由 | 確かめた版 | 項目 |
| --- | --- | --- | --- | --- |
| `ORDER BY` の、`GROUP BY` に無い列（o1）。主キーの全部が `GROUP BY` にあるテーブルの列は除く（o3） | 拒否 | MySQL は列を修飾名で出力する。主キーの免除は `SELECT` 句と同じ規則で決められる | 14〜18 | B-217 |
| `ORDER BY` の別名・集約（o4、o5） | 出力 | 受理される | 14〜18 | B-217 |
| `HAVING` が、修飾名でない識別子（別名）を読む（h7） | 拒否 | MySQL は列を修飾名で出力するので、`HAVING` の中の単独の識別子は別名。PostgreSQL は `HAVING` で別名を読めない | 14〜18 | B-217 |
| `HAVING` の、`GROUP BY` に無い列（h1） | 追加なし | `SELECT` 句にも同じ列があり、`SELECT` 句の検査が拒否する。`SELECT` 句に無い列は MySQL が受け付けない（21.2） | 14〜18 | — |
| `CASE` の枝、`UNION` の同じ位置、列同士の比較で、片方が boolean 列と解決でき、もう片方が数のリテラルか boolean でない列 | 拒否 | 14〜18 が拒否する | 14〜18 | B-218 |
| 同じで、もう片方が関数や式（型が分からない） | 出力して注意 | 推論しない | — | B-218 |
| 単純な `CASE` の左辺と各 `WHEN` の値、`IN` の左辺と各要素、`BETWEEN` の左辺と各境界（`NOT` つきも）の 1 組が、boolean 列と、数のリテラルか boolean でない列 | 拒否 | 14〜18 が拒否する（`42883`） | 14〜18 | B-283 |
| 同じ組で、もう片方が関数や式（型が分からない） | 出力して注意 | 推論しない | — | B-283 |
| boolean 列（またはビューを通した boolean 列）を `IN` / `BETWEEN` の左辺、`COALESCE` / `IFNULL` / `NULLIF` の引数に使い、他の被演算子がすべて `TRUE` / `FALSE` / `NULL` か解決できた boolean 列（`IN` の副問合せは 1 列の解決できた boolean 列で、`UNION` と式を含まない） | 出力 | 14〜18 が受け付ける。`boolean` と分かる被演算子だけを数え、式の型は推論しない | 14〜18 | B-289 |
| 同じ形で、他の被演算子に数、boolean でない列、型の分からない式、解決できない列がある、または副問合せが式や `UNION` を選ぶ | 拒否 | 出力して PostgreSQL が拒否すると復元が止まる（型の分からない式や `UNION` は 14〜18 が受け付けるものも拒否する） | 14〜18 | B-289 |
| 緩めた `COALESCE` / `IFNULL` / `NULLIF` の呼び出しや `IN` / `BETWEEN`（`NOT` つきも）の述語の結果を数として使う形（数か boolean でない列との比較、算術、boolean を取らない関数の引数、数との `CASE` / `UNION` の合流、入れ子の呼び出し） | 拒否 | 14〜18 が拒否する（`42883` / `42804`） | 14〜18 | B-289 |
| 緩めた `COALESCE` / `IFNULL` / `NULLIF` や `IN` / `BETWEEN` の結果を出力列にしたビュー、または派生テーブルを通して、その列を数として使う形 | 拒否 | ビューと派生テーブルの boolean 出力列を引き継ぐ | 14〜18 | B-289 |
| boolean にならない列が、そのまま条件の位置にある（`IF` の第 1 引数、`CASE WHEN`、`WHERE`、`HAVING`、`ON`、`AND` / `OR`、`NOT`） | 拒否 | PostgreSQL は条件に boolean を要求する（`42804`） | 17（統合テストは 14〜18） | B-277 |
| 同じ位置の、型を解決できない列（派生テーブル、サブクエリの中など） | 出力して注意 | 推論しない | — | B-277 |
| boolean 列をそのまま出すビューの列（`v_flag.active`）を、boolean 列と同じに扱う | 拒否 | ビューの出力列が表の boolean 列の別名なら、その列は boolean（MySQL の出力にある）。ビューの出力列が式なら型が分からないので、出力 | 14〜18 | B-280 |
| 別名つきテーブルの主キーで `GROUP BY` している列（a1、a2、a10） | 出力（`GROUP BY` の注意はそのまま） | 別名を表に解決して、主キーの免除を当てる | 14〜18 | B-276 |
| 式の中の列が全部 `GROUP BY` にある（または定数だけの）`SELECT` 句の式（e1、e2、e4、e6、e8） | 出力 | 受理される。式の中に集約・サブクエリがあるものは今のまま | 14〜18 | B-219 |
| 主キーの一部だけ、`UNIQUE` だけ、片方のテーブルの主キーだけ（a6、a7、a9） | 拒否のまま | 拒否される | 14〜18 | — |
| boolean 列・生成列を解決した結果が、boolean でも生成でもない（n1、n2、n3、n5、n6） | 出力 | 受理される | 14〜18 | B-220 |
| 解決した列が boolean 列・生成列（n4、n7） | 拒否のまま | 拒否される | 14〜18 | B-220 |
| 列を解決できない（派生テーブルなど）で、名前が boolean 列・生成列と同じ | 拒否のまま（21.4 の例外） | 出力して拒否されるとリストアが止まる | — | B-220 |
| 型が要る形（x 系） | 出力（検出しない） | 推論しない。21.4 の「残る穴」 | 14〜18 | — |

### 21.6 共通の部品（`FROM` の別名とテーブルの対応）

- **置き場所**: `internal/writer/postgresview_scope.go`（新しいファイル）。B-220 で作り、B-218・B-219 が使う。B-217 の `ORDER BY` の検査も、同じ部品の上に作る（別名のあるビューを今のまま過剰に拒否しないため）。
- **中身**: 1 つの `SELECT`（`UNION` の 1 つの枝）の、深さ 0 の `FROM` と `JOIN` から、「修飾子（別名、なければテーブル名）→ テーブル名」を作る。MySQL は `from (`t` join `u` on(...))` と括弧で包み、別名つきは `` `t` `x` `` と出力する。派生テーブル（`(select ...)` `x`）とサブクエリの中は解決しない（解決できない印をつける）。`UNION` の枝とサブクエリは、それぞれ別の対象にする。
- **環境**: `pgViewEnv` の `BoolCols` / `NotOut`（名前の集合）を、テーブルごとの列の属性（boolean、生成列）に置き換える。解決できないときの例外（21.4）のために、名前の集合も残す。B-280 のために、ビューごとの出力列の属性（boolean 列をそのまま出しているか）を足す。ビューは依存の順に変換するので、読む側のビューを変換するときには、読まれるビューの属性が決まっている。
- SQLite 向けのビュー（`sqliteview.go`）には関係しない。

**B-220 の結果（2026-12-23）**: `postgresview_scope.go` を作り、`pgViewEnv` に表ごとの列の属性 `Tables` を足した。ビューの出力列の属性は B-280 で足す。

- `pgSelects` が `UNION` の枝ごとの「修飾子 → 表名」を返し（括弧で囲まれた枝は、括弧を外して読む。B-282）、`resolvePGColumns` が `convert` の前に `修飾子.列` を解決する。
- 解決するのは、修飾子が枝の一番外側の `FROM` / `JOIN` の表を指し、`Defs` のその表にその列があるときだけ。
- **B-220 の時点では、ビューの列は解決しない**（`Defs` は表だけを持つ。boolean 列をそのまま出す列は B-280 で解決するようにした）。ビューを「表の boolean 列ではない」とみなすと、boolean 列をそのまま出すビューの列（`v_flag.flag = 1`）を出力し、PostgreSQL が拒否してリストアが止まる。
- ほかに解決しないもの: 派生テーブル、`(select ...)` の中の列（外側の表を指す相関参照も）、`db`.`table` の表、同じ修飾子の重複、想定外の形の `FROM`。どれも列名だけで判定する（拒否する側）。
- 例外: 解決した結果が boolean でも生成でもなくても、名前が別の表の boolean 列・生成列と同じ列は、相手が boolean になりうる次の形を拒否する。(1) `IN` / `BETWEEN` は、相手が数・文字列・`NULL`（括弧と算術を含む）だけでなければ拒否する（`u.flag in (select t.flag from t)` や `u.flag in (true,false)` は `integer = boolean` になる）。(2) 算術は、隣のオペランドが `TRUE` / `FALSE`、または比較・サブクエリ・`CASE`・`IF` などを含めば拒否する。(3) `COALESCE` / `IFNULL` / `NULLIF` は、引数に同じものがあれば拒否する。列同士の型の比較は B-218 の検査で、列そのものはここでは通す。見るのは列の隣のオペランドだけで、`(u.flag + 1) + (select t.flag from t)` のような離れた型の不一致は見つけない。
- n1、n2、n3、n5、n6 は出力し、n4、n7、`v_flag.flag = 1` は拒否する。統合テストは `TestPostgresViewColumnScope`（拒否する 3 つは、生のビューを PostgreSQL が拒否することも確かめる）。

**B-217 の結果（2026-12-23）**: `ORDER BY`（o1）と `HAVING` の別名（h7）の検査を `checkGroupBy` に足した。

- `HAVING`（h7）: `GROUP BY` がなくても調べる。修飾名でない識別子を、括弧の全部の深さで探し（サブクエリの中は除く）、あれば出力しない。
- `ORDER BY`（o1）: `GROUP BY` のあるビューで、末尾の `asc` / `desc` を外して調べる。`GROUP BY` の項目が全部ただの列なら、式の中の列を 1 つずつ調べる（集約の引数とサブクエリは除く）。そうでなければ、項目がただの列の場合だけ調べる。修飾名でない識別子は出力列の別名として通す。
- `ORDER BY` の主キーの免除は、`pgFromTables` で修飾子（別名）を表に解決して当てる。`SELECT` 句の免除は B-217 の時点では今のまま（別名のあるビューでは免除しない。B-276 で別名を解決するようにした）。
- `UNION ALL` の 2 つ目以降の枝は、B-217 の時点ではどちらの検査もしなかった（B-276 で調べるようにした）。
- 統合テストは `TestPostgresViewOrderByAndHaving`。PostgreSQL 14〜18 と CockroachDB v26.4.0 に復元して確かめた。MySQL 8.0 / 8.4、MariaDB 10.11 / 11.4、MySQL 5.7 / 5.6 / 5.5 の `SHOW CREATE VIEW` でも、拒否する形と出力する形は同じだった（PostgreSQL 17）。
- B-217 の時点の残る穴（`GROUP BY` のない `HAVING` と `ORDER BY`、`ORDER BY` の式の中の別名）は、B-281 で塞いだ。

**B-276 の結果（2026-12-24）**: `GROUP BY`・`HAVING`・`ORDER BY` の検査を、`UNION` の全部の `SELECT` に当てるようにした。

- 枝の切り出し（`pgSelects`。`postgresview_scope.go`）で、先頭の `all` と、枝を囲む括弧を外す。括弧の中の `UNION` も分ける。閉じ括弧の後ろ（`UNION` 全体の `ORDER BY` / `LIMIT`）は、どの枝にも含めない。
- 列の解決と boolean の検査（B-218）の枝の切り出しは、変えていない。
- `SELECT` 句の主キーの免除も、別名を `pgFromTables` で表に解決して当てる（a1、a2、a10）。今まで出力していた、別名つきテーブルの主キーで `GROUP BY` する `UNION ALL` の枝を、新しい検査が落とさないため。`GROUP BY` の列だけでできた式の拒否は変えていない（B-219）。
- 統合テストは `TestPostgresViewOrderByAndHaving` の `u_*` と `r_union_*`。

**B-281 の結果（2026-12-24）**: B-217 の時点で出力していて PostgreSQL が拒否する次の 3 つの形を、理由つきの警告にした。

- `GROUP BY` のない `HAVING` が、集約とサブクエリの外で列を読む（主キーの免除はない）。
- `GROUP BY` のない集約クエリ（`HAVING` があるか、サブクエリの外の `SELECT` 句か `ORDER BY` に集約がある）の `ORDER BY` が、集約とサブクエリの外で列を読む。
- `ORDER BY` の式の中の、表の付かない名前（出力列の別名）。集約の引数の中も見る。項目全体が別名の場合（括弧で囲んだものを含む）は出力する。括弧つきの `UNION` の後ろの `ORDER BY` も調べる。
- MySQL 8.4 / 8.0 / 5.7 は、集約クエリの `ORDER BY` を `SHOW CREATE VIEW` から消すので、そこでは 2 番目の形は `ORDER BY` なしで出力する。統合テストは `TestPostgresViewOrderByAndHaving` で、`SHOW CREATE VIEW` に `ORDER BY` が残るかで期待を分ける。
- 残る穴: `GROUP BY` のない集約クエリの `SELECT` 句の列（`select t.a, count(0) from t`、`select t.a from t having (count(0) > 0)`）は調べず、出力して PostgreSQL が拒否する。サブクエリの中も調べない（外側の列を読む相関参照を含む）。

**B-282 の結果（2026-12-24）**: 括弧で囲まれた `UNION` の枝を、括弧のない枝と同じに検査するようにした。

- B-276 の枝の切り出し（`pgSelects`）を、列の解決（`resolvePGColumns`）、`UNION` の同じ位置の比較、ビューの列の登録（`addView`）にも使う。枝ごとのテーブルは、括弧を外した範囲の `FROM` から読む。
- その結果、括弧で囲まれた枝の中の比較や条件も、解決した列の型で判定する（整数列をそのまま条件にした枝は、警告ではなく出力しない）。
- 統合テストは `TestPostgresViewMixedBoolean` の `p1`〜`p4`。MySQL は `LIMIT` のある枝の括弧を残す。

**B-218 の結果（2026-12-23）**: `CASE` の枝（c1、c2）、`UNION` の同じ位置（u1、u2、u4、u6）、比較の両辺（k1、k3〜k5）の検査を `postgresview_mixed.go` に足した。

- boolean 列は、表が解決できるものだけを数える。相手が数のリテラル（符号・括弧つきを含む）か、解決できた boolean でない列なら拒否する。相手が `NULL` / `TRUE` / `FALSE` なら何もしない。それ以外（式、関数、サブクエリ、文字列、解決できない列）は出力して、「PostgreSQL may refuse it」の警告を出す。
- `IF()` は `CASE` になるので、2 番目と 3 番目の引数を枝として調べる。
- `UNION` は一番外側の枝だけを比べる。派生テーブルやサブクエリの中の `UNION` は調べない。括弧で囲まれた枝も、括弧を外して同じように比べる（B-282）。
- 調べないもの: 別のビューを通して読む boolean 列（B-280 で調べるようにした）、条件に使う整数列（B-277 で調べるようにした）、単純な `CASE` の比較（`case t.flag when 1`。B-283 で調べるようにした）、入れ子の `CASE` の結果の型（`then (case ... then t.flag end) else 1` のように、boolean 列が内側だけにある形）。
- 統合テストは `TestPostgresViewMixedBoolean`。拒否する形は、生のビューを PostgreSQL が拒否することも確かめる（`CASE` / `UNION` は SQLSTATE 42804、比較は 42883）。

**B-280 の結果（2026-12-23）**: 別のビューを通して読む boolean 列（v1、v2、v4、v5）を、表の boolean 列と同じに検査するようにした。

- `pgViewEnv` に、出力するビューの列の属性 `Views` を足した（`postgresview_viewcols.go`）。登録するのは、boolean 列をそのまま出す出力列だけ（B-288 で、boolean でない列を素通しする出力列も登録するようにした）。`UNION` は、同じ位置のどれかの枝がそうなら boolean とする（PostgreSQL が受け付ける `UNION` なら、結果は boolean になる）。括弧で囲まれた枝の列も解決し、同じに扱う（B-282）。理由の文では、列を読むビューの名前も示す。
- 登録は、ビューを出力すると決めた後に行う。依存の順に変換するので、ビューを 2 段以上通しても伝わる。
- 式の出力列は登録せず、今までと同じに扱う（名前が表の boolean 列・生成列と同じなら拒否し、boolean 列との比較は「PostgreSQL may refuse it」の警告）。
- ビューの列の名前は、名前の集合 `BoolCols` に足さない（同じ名前の式の列まで拒否してしまうため）。
- 残る穴: 派生テーブルやサブクエリの中で読むビューの列は、表の列の名前だけで判定する（名前を変えた boolean 列は見つけない）。式の出力列が PostgreSQL で boolean になるもの（`a > 0 AS positive`、boolean 列だけの `CASE` など）を数として使うビューは、型が分からないので出力し、PostgreSQL が拒否する。boolean でない列を素通しする列は、B-288 で登録するようにした。
- PostgreSQL が受け付けるのに拒否する形（表の boolean 列と同じ）: 相手が boolean でも、`IN` / `BETWEEN` の左の boolean 列（`active in (true,false)`、`active not in (select t.ok ...)`、`active between false and true`）と、`COALESCE` / `IFNULL` / `NULLIF` の引数の boolean 列は拒否する（B-289 で、相手がすべて boolean と分かる形は出力するようにした）。
- 統合テストは `TestPostgresViewThroughView`。拒否する形は、生のビューを PostgreSQL が拒否することも確かめる（SQLSTATE 42883）。

**B-277 の結果（2026-12-24）**: boolean にならない列が、そのまま条件の位置にあるビューを出力しないようにした（`postgresview_condition.go`）。

- MySQL の `SHOW CREATE VIEW`（`n INT`）: `IF` / `CASE` の条件は、どの版も列のまま出力する。`WHERE` / `AND` / `ON` / `NOT` は、MySQL 5.5 / 5.6 / 5.7 が列のまま（`not(n)` も）、MySQL 8.0 / 8.4 と MariaDB 10.11 / 11.4 が `<> 0`（`NOT` は `= 0`）を足す。（`CASE` は MySQL 8.4 と MariaDB 11.4、ほかの版は `IF` で確かめた。）PostgreSQL 17 は、整数を条件にすると `42804` で拒否する。
- 調べる位置: `IF` の第 1 引数、`CASE WHEN`（単純な `CASE x WHEN v` の `x` と `v` は対象外）、`WHERE`、`HAVING`、`ON`、`AND` / `OR` の項（`SELECT` 句の中も）、`NOT`。括弧で包んだ列も同じ。`BETWEEN` の `AND` は条件の `AND` ではない（MariaDB 11.4 は `BETWEEN` の下限の `CASE` を括弧なしで出力するので、`CASE ... END` は飛ばして判定する）。`HAVING` と `OR` の `<> 0` は、MySQL 8.4 と MariaDB 11.4 で確かめた。`XOR` は、前から変換の対象外で出力しない。
- 列の型は、B-220 の部品で解決する。boolean になる列は今のまま出力し、boolean にならない列は出力しない。解決できない列（派生テーブル、サブクエリの中、列を素通ししないビューの列。素通しの非 boolean 列は B-288 で解決するようにした）は、「PostgreSQL may refuse it」の警告を付けて出力する。
- 却下: `<> 0` を足して出力する（条件の範囲の書き換えを誤ると、結果の違うビューになる）。`IF` / `CASE` だけを直す（MySQL 5.x の他の位置の見逃しが残る）。
- 調べないもの: 式やリテラルを条件にする形（`n + 1`、`coalesce(...)`、`where 1`）。
- 統合テストは `TestPostgresViewCondition`。`IF` / `CASE` の形で、復元と、生のビューを PostgreSQL が拒否することを確かめる。

**B-283 の結果（2026-12-24）**: 単純な `CASE`、`IN`、`BETWEEN`（`NOT IN` / `NOT BETWEEN` も）の、boolean 列と整数の混在を `postgresview_mixed.go` で調べるようにした。

- 左辺と、各 `WHEN` の値・各要素・各境界を、1 組ずつ B-218 の規則で判定する。まとめて判定しない（`null in (flag, 1)` まで拒否しないため）。`IN` のサブクエリは、型の分からない 1 つの値とする。
- `IN` / `BETWEEN` の左辺が boolean 列の形は、今までと同じに `checkBool` が先に拒否する（緩めるのは B-289）。
- 残る穴（PostgreSQL 17 が `42883` で拒否するが、出力する）: boolean 列を含まない組の型の不一致（左辺の `TRUE` と数の `true in (flag, 1)`、`true between flag and 1`）、サブクエリや派生テーブルの中の組（列の表が解決できないので、`a in (flag, 2)` を警告なしで出力する）、行の比較（`(a, flag) in ((1, 1))`）、`case null when flag`（`NULL` の左辺を `text` にする）、サブクエリが出す列との不一致（`a in (select t.flag from t)`。サブクエリは型の分からない値で、相手が boolean 列でなければ警告もしない）。
- CHECK 制約はこの組の判定を通らない（`CHECK (a IN (flag, 2))` は出力して PostgreSQL が拒否する）。
- MariaDB と MySQL 5.5 / 5.6 は `TRUE` / `FALSE` を `1` / `0` で保存する（MySQL 5.6.51 の `SHOW CREATE VIEW` で確かめた。5.5 は `TestPostgresViewColumnScope` の前提）。`case flag when true` と `true in (flag, false)` は、数との比較になって出力しない（PostgreSQL も拒否する形）。`(a > 15) between flag and true` は `... and 1` になり、左辺の式と `1` の組に boolean 列がない（上の残る穴）ので、復元が止まる。
- CockroachDB v26.4.0 は `null in (flag, 1)` を拒否する（リスト全体を 1 つの型にする）。PostgreSQL 14〜18 は受け付けるので、出力する。統合テストは、このビューを CockroachDB では作らない。
- 統合テストは `TestPostgresViewMixedBoolean` の `s1`〜`s3`、`i1`〜`i3`、`b1`〜`b4`、`o1`〜`o4`、`q1`〜`q3`。拒否する形は、生のビューを PostgreSQL が拒否することも確かめる（SQLSTATE 42883）。

**B-288 の結果（2026-12-24）**: ビューが素通しする非 boolean 列も、型を問わず `Views` に登録し、表の列と同じに扱うようにした（比較、`CASE` の枝、`UNION` の同じ位置、条件の位置）。

- `UNION` のビューの列は、どれかの枝が boolean 列なら boolean、全部の枝が非 boolean の素通し列なら非 boolean、それ以外（数のリテラル、`NULL`、式の枝がある）は登録しない。
- boolean 列と同じ名前の非 boolean 列は、ビューを通しても `checkSharedName` で判定する。列名だけで拒否していた形（`flag = 1`、`flag + 1`、`flag in (1, 2)`）は出力するようになる。
- 残る穴: 表の列と同じに扱うので、boolean 列と同じ名前の `VARCHAR` などの列をビューから読んで、数と比較する・計算する・`SUM()`・`AVG()`・`ABS()` に渡す形と、整数などの文字列でない列を `UPPER()`・`LOWER()`・`SUBSTR()`・`TRIM()`・`REPLACE()` に渡す形は、列名だけでは拒否していたが、出力して PostgreSQL が拒否するようになる（`checkSharedName` が見る関数は `COALESCE()` と `NULLIF()` だけ）。boolean 列を含まない型の不一致、派生テーブルやサブクエリの中の列、式の出力列は、今までと同じに判定しない。
- 統合テストは `TestPostgresViewThroughViewNotBoolean`。拒否する形は、生のビューを PostgreSQL が拒否することも確かめる（SQLSTATE 42883 と 42804）。

**B-289 の結果（2026-12-29）**: boolean 列（とビューを通した boolean 列）を `IN` / `NOT IN` / `BETWEEN` / `NOT BETWEEN` と `COALESCE` / `IFNULL` / `NULLIF` に使う形を、他の被演算子がすべて boolean と分かるときだけ出力するようにした（`postgresview_mixed.go`、`postgresview.go`）。

- boolean と分かる被演算子は `TRUE` / `FALSE` / `NULL` と、解決できた boolean 列だけ。`IN` / `BETWEEN` の他の被演算子と `COALESCE` / `IFNULL` / `NULLIF` の引数がすべてそうでなければ、今のまま理由つきで拒否する（型の分からない式は推論しない）。`IN` の副問合せは、`UNION` を含まず 1 列の解決できた boolean 列を選ぶものだけを出力する。
- 引数がすべて boolean の `COALESCE` / `IFNULL` / `NULLIF` と、被演算子がすべて boolean の `IN` / `NOT IN` / `BETWEEN` / `NOT BETWEEN` の述語も boolean の式として扱う。その結果を数として使う形（数か boolean でない列との比較、算術、boolean を取らない関数の引数、数との `CASE` / `UNION` の合流）と、引数に boolean と他の型が混ざる呼び出しは拒否する。入れ子の呼び出しは外側の引数が「boolean と分かる被演算子」ではないので、今のまま拒否する（数として使う形に限らない）。
- ビューの出力列（`addView`）に加え、派生テーブルの boolean 出力列も解決するようにした（`resolvePGColumns`、`pgBooleanColumns`）。緩めた `COALESCE` や `IN` / `BETWEEN` の結果を出力列にしたビューや派生テーブルを通して、その列を数として使う形は出力しない。
- 列を解決できない（名前だけが boolean 列と同じ）列の `IN` / `COALESCE` などと、CHECK 制約の判定は変えていない。
- 残る穴: 型が分からない式や `UNION` を含む副問合せは、PostgreSQL が受け付ける形でも拒否する（`flag in (true, a > 0)`、`flag in (select flag from t union select ok from t)`）。`IN` / `BETWEEN` の左辺が boolean の式（`coalesce(flag,false) in (flag, true)` など）の被演算子は、左辺が列のときと同じく推論しない。
- 統合テストは `TestPostgresViewBooleanOperands`。出力する形は PostgreSQL 14〜18 と CockroachDB で復元でき、拒否する形は生のビューを PostgreSQL が拒否することを確かめる。CockroachDB で判定が違った形はなかった。

**B-219 の結果（2026-12-24）**: `GROUP BY` の列だけでできた `SELECT` 句の式（e1、e2、e4、e6、e8）を出力するようにした。

- 式の中の列を `ORDER BY` と同じ部品（`ungroupedColumns` と主キーの免除）で 1 つずつ調べ、全部が `GROUP BY` にあるか、主キーの全部が `GROUP BY` にある表の列なら出力する。表の付かない名前を含む式は出力しない。集約とサブクエリを含む式は、今までどおり調べない。
- `ORDER BY` と違い、`GROUP BY` に式があるときも列を全部調べる（`GROUP BY UPPER(c)` で `c` を読む式を出力しないため）。そのため、`GROUP BY` の式を含む別の式（`GROUP BY UPPER(c)` の `CONCAT(UPPER(c), 'x')`）は、PostgreSQL が受け付けるが出力しない。
- `SELECT` 句の主キーの免除は、別名の有無によらず、`pgFromTables` で修飾子を表に解決して当てる。表と同じ名前の派生テーブルの列は、その表の主キーで免除しない（今までは、列だけの項目で免除して、PostgreSQL が拒否しうるビューを出力していた）。
- 残る穴: 型が合わない式（整数列を `GROUP BY` した `UPPER(n)` など。21.3 (3) の x 系）は、今まではグループ化の検査で拒否していたが、出力して PostgreSQL が拒否する。
- 統合テストは `TestPostgresViewGroupedExpression`。拒否する形は、生のビューを PostgreSQL が拒否することも確かめる（SQLSTATE 42803）。

### 21.7 B-217 〜 B-220 への反映

- **B-217**: 概要を、21.2 に合わせて直す。`HAVING` の `GROUP BY` に無い列は、MySQL では `SELECT` 句の列だけで、今の検査が拒否する。足すのは、`ORDER BY` の列（o1）と、`HAVING` が別名を読む形（h7）。
- **B-218**: 依存に B-220 を足す（部品を使う）。ビュー経由の形（v1、v2、v4、v5）は B-280 に分けた。
- **B-219**: 依存に B-220 を足す（部品を使う）。
- **B-220**: 部品を作ること、列を解決できないときは今のとおり拒否することを足す。

### 21.8 確認していないこと

- PostgreSQL 13 以前、19 以降。ビューを作れるかだけを見た。行の結果が MySQL と一致するかは、B-064 の `TestPostgresViews` に任せる（14 / 17 / 18）。
- MySQL 8.4 の `SHOW CREATE VIEW` だけを見た。MySQL 8.0 / 5.7 / 5.6 と MariaDB の出力（括弧、`CASE`、別名）が同じ形かは確かめていない。
- 形の網羅: サブクエリの中、`WITH ROLLUP`、ウィンドウ関数、`DISTINCT`、`GROUP BY` の別名と位置の指定は見ていない。型が要る形（x 系）も一部だけ。
- 実機の確認に使ったスクリプトはリポジトリに入れていない（コードを変えない項目のため）。再現は、21.1 の表と、21.3 の形（MySQL の `SHOW CREATE VIEW` の本文を `"` に直したもの）を `CREATE VIEW` に流せばよい。

## 22. MySQL 向けのデータファイルをトランザクションで包む効果（B-136）

確認日: 2026-11-30。この測定ではコードは変えていない（実装は 22.9）。PostgreSQL と SQLite 向けのデータファイルは `BEGIN;` / `COMMIT;` で包むが、MySQL 向けは包まないので、復元では `INSERT` 1 文ごとに commit される。包むと復元が速くなるかを実機で測り、**包むと復元は約 2.8 倍速くなる**ことを確かめた。実装は別の項目にする（22.7）。

### 22.1 確かめ方

- サーバー: MySQL 8.4.13（`mysql:8.4`、`--character-set-server=utf8mb4`）。`innodb_flush_log_at_trx_commit=1`、`sync_binlog=1`、`log_bin=1`（8.4 の既定のまま。設定は変えていない）、`innodb_buffer_pool_size=128MB`。Docker は OrbStack（8 CPU、メモリ 8GB、overlay2）。
- データ: `task sample:big ROWS=1000000 ROWSIZE=short` で作った `sample_big.int_short`（`BIGINT` の主キー、`INT`、`VARCHAR(32)` の 3 列、100 万行）。`--target mysql` でダンプした `sample_big.10-data.int_short.sql` は 27,698,971 バイト、`INSERT` は 1001 文（1 文に約 1000 行）。
- 「今の形」はダンプしたまま。「包んだ形」は、ダンプしたファイルを手で書き換えて作った（コードは変えていない）。
  - **B（`START TRANSACTION`）**: 最初の `INSERT INTO` の前に `START TRANSACTION;` を、末尾に `COMMIT;` を足す。
  - **C（`SET autocommit=0`）**: 最初の `INSERT INTO` の前に `SET autocommit=0;` を、末尾に `COMMIT;` を足す。
- 復元: 同じコンテナで、毎回 `DROP DATABASE sample_big` → スキーマファイルを流す（測らない）→ データファイルを `docker exec -i <container> mysql -uroot ... < file` で流す、の時間だけを測った。**各 3 回**、A → B → C の順を 3 周した。終わるたびに `COUNT(*)` が 1000000 であることを確かめた。

### 22.2 復元の時間（`mysql` クライアント）

| 形 | 3 回の時間（秒） | 中央値 | 最小 | 最大 |
| --- | --- | --- | --- | --- |
| A: 今の形（包まない） | 8.21、8.10、7.74 | **8.10 s** | 7.74 | 8.21 |
| B: `START TRANSACTION;` と `COMMIT;` | 3.31、2.90、2.92 | **2.92 s** | 2.90 | 3.31 |
| C: `SET autocommit=0;` と `COMMIT;` | 3.00、2.95、2.94 | **2.95 s** | 2.94 | 3.00 |

- 包むと 8.10 s → 2.92 s（中央値で **約 2.8 倍速い**）。B と C に差は無い（0.03 s。ばらつきの範囲）。
- 遅い理由は、`log_bin=1` と `innodb_flush_log_at_trx_commit=1` で、commit のたびに redo log とバイナリログの fsync が起きるため（1001 回）と考えられる。**fsync の回数が原因かは確かめていない**（`innodb_flush_log_at_trx_commit=2` や `skip-log-bin` での比較はしていない。この項目は既定値での比較だけ）。
- 絶対値は、この環境（OrbStack、ホストのディスク）のもの。比に意味がある。fsync が速い環境（NVMe に直接マウント、tmpfs など）では差が小さくなりうる。

### 22.3 `docker-entrypoint-initdb.d` と `mysql` クライアントの復元

- どちらの形も、100 万行が復元できた（`COUNT(*) = 1000000`）。
  - `mysql` クライアント: A、B、C すべて 100 万行（22.2 の各回で確認）。
  - `docker-entrypoint-initdb.d`: `docker create` した空の `mysql:8.4` に `docker cp` で `sample_big.00-schema.sql` と、A または B のデータファイルを `/docker-entrypoint-initdb.d/` に置き、`docker start` した。どちらも終了コード 0 で起動し、100 万行が入っていた。C はこの経路では試していない（B と同じ働きのため）。
- 起動から接続できるまでの時間は、A が 15.7 s、B が 9.5 s（**1 回ずつ**。サーバーの初期化を含むので中央値は取っていない。傾向を見るだけの値）。

### 22.4 途中で文が失敗したとき

100 万行の表のデータファイルの、500 番目の `INSERT` のあとに、主キーが重複する 1 文（`INSERT INTO int_short VALUES (1,0,'dup');`）を足して流した（`mysql` クライアントは `--force` なし。エラーで止まる）。

| 形 | クライアントの終了コード | 残った行 |
| --- | --- | --- |
| A: 今の形 | 1（`ERROR 1062 ... Duplicate entry '1'`） | **508,807 行**（失敗した文より前の `INSERT` が commit 済み） |
| B: `START TRANSACTION;` と `COMMIT;` | 1（同じエラー） | **0 行**（接続が切れて、開いていたトランザクションが rollback された） |

- `docker-entrypoint-initdb.d` では、どちらも同じ `ERROR 1062` でコンテナが終了コード 1 で終わる（初期化に失敗する）。コンテナは使えないので、残る行の違いは実際には見えない（クライアントの結果と同じになる）。
- **包むと、1 ファイルが全部入るか、何も入らないかになる**（InnoDB の表のとき）。今の形は、途中までが入った状態で止まる。

### 22.5 非 InnoDB の表

InnoDB の表 `inno` と MyISAM の表 `myi` を作り、同じ列の主キーの重複で 5 文目が失敗する 6 文を流した（`mysql` クライアント）。

| 形 | `inno` の行 | `myi` の行 |
| --- | --- | --- |
| 包まない | 3 | 3 |
| 包む | **0**（rollback された） | **3**（rollback されない） |

- **MyISAM の表は、包んでも rollback されない**。失敗したときの残り方が InnoDB と違う（失敗までの行が残る）。包む場合の「全部入るか、何も入らないか」は InnoDB の表だけの保証で、MyISAM などの表には当てはまらない。
- 失敗したとき、クライアントは `ROLLBACK` を送らず接続を切る。サーバー側の暗黙の rollback で `inno` は 0 行になった（上の表）。
- データファイルには DDL を入れていない（スキーマは別のファイル）ので、トランザクションの途中で暗黙の commit は起きない。

### 22.6 包む場合の形（案）

- **`START TRANSACTION;` と `COMMIT;` を使う**。`SET autocommit=0;` と速さは同じ（22.2）。`SET autocommit=0` は、`COMMIT;` のあとも、同じ接続でそのあとに流れるファイルの `autocommit` を 0 のままにする（`cat a.sql b.sql | mysql` のように 1 接続で複数のファイルを流す使い方のとき、後ろのファイルが commit されずに終わりうる）。**これは測っていない。仕様から考えたこと**。`START TRANSACTION` は `COMMIT` で閉じるので、接続の状態を残さない。
- 位置: ヘッダの `SET` と `USE` のあと、最初の `INSERT` の前に `START TRANSACTION;`、最後の `INSERT` の後ろに `COMMIT;`。PostgreSQL 向けの `BEGIN;` / `COMMIT;`（`internal/writer/postgres.go`）と同じ並び。
- **決定性・差分の局所性への影響**: `INSERT` の区切りは行の内容のハッシュで決めるので、`START TRANSACTION;` / `COMMIT;` で変わらない。変わるのは各データファイルに 2 行が足されることだけで、**実装後の最初のダンプは全データファイルに 2 行の差分が出る**（行の差分ではないが、全ファイルに出る）。
- 1 ファイルが 1 つのトランザクションになるので、大きい表では undo log とバイナリログのトランザクションが大きくなる。27MB（100 万行）では問題は見えなかったが、**これより大きい表は測っていない**。レプリカのあるサーバーへの復元では、1 つの大きいトランザクションがレプリケーションの遅れになりうる（**測っていない。推測**）。
- 採るなら、MySQL 向けのデータファイルを包むのは `--target mysql` のときだけ。SQLite・PostgreSQL 向けは今のまま。

### 22.7 結論と、実装の別項目

- **包む価値がある**: 既定のサーバーの設定で、100 万行の復元が 8.10 s → 2.92 s。失敗時は、InnoDB の表では何も残らない（22.4）。
- 欠点は、初回に全データファイルの差分が出ることと、非 InnoDB の表は rollback されないこと（22.5）。後者は今の形でも同じ（部分的に残る）ので、悪化はしない。
- 実装は別の項目にする（`docs/backlog/`）。実装のときに README の出力形式の節も更新する。B-243 で実装した（22.9）。

### 22.8 確認していないこと

- MySQL 8.0、5.7、5.6、MariaDB。8.4.13 だけを測った。5.6 / 5.7 は `START TRANSACTION` を使えるが、速さは測っていない。
- `innodb_flush_log_at_trx_commit=2`、`sync_binlog=0`、`skip-log-bin` などの設定。既定値だけを見た。
- 100 万行（約 27MB）より大きい表、行が大きい表（BLOB の `int_large` など）。包んだときの undo log、バイナリログ、メモリの大きさ。
- `str_short`（`CHAR(32)` の主キー、順序がばらばらの挿入）と `nokey_short`（主キー無し）。`int_short` だけを測った。主キーが挿入順でない表では、commit の回数のほかに、ページ分割の費用があるので、比が変わりうる。
- 複数の接続での並列の復元、外部キーがある表（`FOREIGN_KEY_CHECKS=0` のまま）。
- 実機の確認に使ったスクリプトはリポジトリに入れていない（コードを変えない項目のため）。再現は、`task sample:big ROWS=1000000 ROWSIZE=short`、`--target mysql` でのダンプ、22.1 の書き換え（最初の `INSERT INTO` の前と末尾に足す）、空の `mysql:8.4` に `docker exec -i ... mysql < file` で流す、の順。

### 22.9 実装（B-243）

- `--target mysql` のデータファイルは、22.6 の形で包む。既定。`--no-transaction`（`dump.Options.NoTransaction`）は、B-243 より前の出力とバイト一致する形にする。`--target sqlite` / `postgres` に指定すると使い方のエラー。
- 2 行はファイルのヘッダとフッタではなく、`datafile.Stream.WrapStatements` が、ファイルの最初の `INSERT` の直前と最後の `INSERT` の直後に書く。このため `INSERT` の無いファイル（空の表、`--no-data-table`、`--where` で 0 行）には書かない。`--rows-per-file` で分けた表は、ファイルごとに 1 トランザクション。`INSERT` の区切り（`--max-insert-bytes` の数え方も）とファイルの区切りは変わらない。
- スキーマ、ルーチン、ビュー、トリガ、イベントのファイルは包まない（DDL は暗黙に commit される）。
- 確認（2026-12-23）: 統合テスト `TestMySQLDataFilesAreTransactions` は、複数ファイルに分かれる表と空の表を持つ DB のダンプを復元し、2 回の実行と `--jobs 3` の出力がバイト一致し、2 行を除くと `--no-transaction` の出力と同じになることを確かめる。`task test:integration`（MySQL 8.0 / 8.4）、`:mariadb`（10.11 / 11.4）、`:mysql57`、`:mysql56`、`:mysql55`、`:mysql9` が通った。`task test:integration:tidb`（TiDB v8.5.7）では `TestTiDBRoundTrip`（TiDB と MySQL 8.4 への復元）、`TestTiDBRefusesParallelJobs`、`TestMySQLDataFilesAreTransactions`（TiDB への復元）が通った。タスク全体は、ビューと `check` などの別のテストが TiDB で失敗し、通っていない。大きいファイルのトランザクションは TiDB で試していない。
- 出力を読み戻す `internal/dumpread`（`scan --dump-dir`、`scan-k --dump-dir`）は、この 2 行を読み飛ばす。`INSERT` の途中にあればエラー。2 行の無いファイルも今までどおり読む。
- 22.8 の確認していないことは、実装の後も測っていない（大きい表の undo log、バイナリログ、レプリカの遅れ、他のサーバーでの速さ）。

## 23. 読み出しの失敗後に `rows.Close()` が残りを読み捨てる時間とロックの保持（B-145）

確認日: 2026-12-01。コードは変えていない。`EachRow` は、書き込みや値のエラーで戻るとき、`defer rows.Close()` が結果の残りをワイヤから読み捨てる（`internal/source/rows.go`）。この間、`dump.Run` は戻らず、グローバル読み取りロックも解放されない。この時間を 3,000 万行で測り、**失敗の位置が先頭に近いほど長く、10% で失敗すると約 9.5 秒**かかることを確かめた。review ledger R-084 の「数秒」は、この規模でも桁は合っていた。採る方針は「今のまま」（23.5）。

### 23.1 確かめ方

- サーバー: MySQL 8.4.13（`mysql:8.4`、`--character-set-server=utf8mb4 --innodb-buffer-pool-size=1G`、他は既定）。Docker は OrbStack（8 CPU）。クライアントは別のホストからの TCP（`host.docker.internal`）。Go 1.26.0。
- データ: `b145.big`（InnoDB、`BIGINT` の主キー、`INT`、`CHAR(40)`、`VARCHAR(40)`。**3,000 万行**、データ 3.35 GB、約 112 バイト/行）と `b145.big2`（同じ形、9,562,960 行。`--jobs 2` で、もう一方の読み出し接続が読む相手）。
- 測定: `dump.Run` を呼ぶ、リポジトリに入れないテスト。`Options.Writer` を包み、`big` の N 行目の `Write` が失敗を返す。**行は書かず数えるだけ**にした（3 GB 超を書かないため）。読み捨ては書き込みと無関係なので、失敗後の時間には影響しない。失敗前の時間（`start→inject`）だけが、実際のライタより短い。
- 失敗の位置は 10%（300 万行目）と 90%（2,700 万行目）。失敗を返した時刻から `Run` が戻るまでを `inject→Run_return` とした。ロックの保持は、失敗を返した時刻に別接続から `INSERT INTO b145_probe.p () VALUES ()` を 1 回出し、それが終わるまでの時間（`probe_INSERT_wait`）で測った。`global read lock released` のログの時刻も記録した。
- 条件: `--jobs 1` と `--jobs 2`、非 InnoDB の表（MyISAM を 1 つ足す）の有無。**各条件 1 回**の測定（中央値は取っていない）。

### 23.2 結果

| 条件 | 失敗の位置 | 失敗から `Run` が戻るまで | 別接続の `INSERT` の待ち |
| --- | --- | --- | --- |
| `--jobs 1`、InnoDB だけ | 90% | 1.10 s | 0.03 s（ロックなし） |
| `--jobs 1`、MyISAM あり | 10% | **9.46 s** | **9.47 s** |
| `--jobs 1`、MyISAM あり | 90% | 0.88 s | 0.89 s |
| `--jobs 2`、InnoDB だけ | 10% | 8.14 s | 0.01 s（ロックなし） |
| `--jobs 2`、InnoDB だけ | 90% | 1.05 s | 0.01 s（ロックなし） |
| `--jobs 2`、MyISAM あり | 10% | **9.64 s** | **9.64 s** |
| `--jobs 2`、MyISAM あり | 90% | 0.75 s | 0.76 s |

- 参考: 失敗しない `--jobs 1`（`big` 3,000 万行と `big2` を読む）は 30.6 s（約 130 万行/秒）。失敗前の経過は 10% で 2.3〜4.3 s、90% で 20.7〜26.0 s。読み捨ては約 280〜340 万行/秒で、通常の読み出しより速い（値を `Scan` せずに捨てる）。**読み捨ての時間は、残りの行数にほぼ比例する**（10% では残り 2,700 万行に 9.5 s）。
- **ロックが保たれるのは、非 InnoDB の表があるときだけ**。そのとき `INSERT` の待ち時間は `Run` が戻るまでと一致する（ロックは `Snapshot.Close` の接続を閉じる所で解放される）。ログの `global read lock released` も、失敗から `Run` が戻る時刻と一致した（9.46 s、0.88 s、9.64 s、0.75 s）。
- **`--jobs 2` 以上でも、InnoDB の表だけなら、ロックは全接続のスナップショットを始めた直後に解放済み**（`startParallel`。ログで取得と解放の間は 2 ms）。したがって B-145 の概要の「`--jobs` が 2 以上のとき」は正しくない。保持されるのは、非 InnoDB の表があるときだけ（`--jobs` の値によらない）。InnoDB だけの場合の遅れは、`Run` が戻るのが遅れるだけで、ソース側の書き込みは止まらない。
- ロックを持つ全期間は、失敗前の読み出しを含めて 21〜26 s（MyISAM ありの 90%）。読み捨ての分は、それに足される時間で、**3,000 万行の表では最大で約 9.6 s**。

### 23.3 失敗した `EachRow` の後で、同じ `Snapshot` を使う経路

`rg` と読みで確かめた（コメントは信用せず、呼び出しを追った）。**無い**。

- 本番のコードで `EachRow` を呼ぶのは `internal/dump/dump.go` の `writeTable` の 1 か所だけ（`Snapshot.Rows` は `EachRow` を集めるテスト用の関数。R-086）。
- `writeTable` は読み出しのエラーを返す。`writeTables` は `eachTable` の結果を `firstError` で調べ、エラーがあれば返す。`dumpDB`、`Run` もそのまま返す。失敗した読み出しの後に、`snap` や `snap.Readers()` で読み出し・`SHOW` を続ける呼び出しは無い。
- `eachTable` は、失敗を受けた読み出し接続で次のテーブルを始めない。`fn` が失敗を返すとすぐに `cancel()` を呼び、各ループは `ctx.Err() == nil` を見てから次を取る。ほかの読み出し接続も、取り消された ctx で止まる（ドライバが取り消しで接続を閉じると考えられるが、**これは測っていない**）。
- `Run` の後始末で `Snapshot.Close` が呼ばれる。`Close` は各接続へ `ROLLBACK` を送ってから接続を閉じる。失敗した接続は `rows.Close()` が読み捨てを終えているので、`ROLLBACK` が通る。取り消されて閉じた接続での `ROLLBACK` のエラーが `Run` の戻り値に混ざるかは、**確かめていない**。
- 同じ `Snapshot` を使い続ける性質を使うのは `internal/source/source_test.go` の `TestEachRowStopsOnCallbackError` だけ。`kanon` と `scanrun` も `source.Open` を使うが、`EachRow` は呼ばない。

### 23.4 案の比較

| 案 | 失敗から戻るまで（最悪） | ロックの保持 | 費用・リスク |
| --- | --- | --- | --- |
| A: 今のまま（`rows.Close()` が読み捨てる） | 9.5 s（3,000 万行、10% で失敗） | その間も保つ（非 InnoDB のとき） | 無い。読み出しエラーのときも同じ経路で、接続は健全なまま `ROLLBACK` できる |
| B: 失敗時に接続を捨てる（失敗した読み出しの ctx を取り消す、または接続を閉じる） | ほぼ 0（接続が閉じるまで） | 戻った時点で解放 | `EachRow` の戻り値が接続を壊す。`TestEachRowStopsOnCallbackError` の性質が無くなる（23.3 のとおり本番は使わない）。`Close` の `ROLLBACK` が閉じた接続でエラーになる経路を直す必要がある。**測っていない** |
| C: 読み出しだけを取り消す（別接続から `KILL QUERY`） | ほぼ 0 | 戻った時点で解放 | 接続が 1 本増える。サーバーで `KILL` の許可が要る。**測っていない**。取り消しの競合（次の文を殺す）の扱いが要る |

### 23.5 採る方針

- **今のまま（A）にする**。理由: 追加の時間は失敗した実行の終わりの最大約 9.6 s で、3,000 万行の表で、失敗が先頭近くのときだけ。成功した実行・出力・決定性には影響しない。ロックは、非 InnoDB の表があるとき、成功した実行でも全期間（21〜26 s）保たれているので、失敗で伸びる分は、それと同じ桁に収まる。
- R-084 の理由のうち、「同じ `Snapshot` の性質を失う」は、本番のコードでは使っていない（23.3）ので、理由としては弱い。**却下は変えない**が、根拠は「時間が有限で、行数に比例し、3,000 万行で約 10 s」に置き換える。
- B は、`Close` の `ROLLBACK` の扱いを直せば実装できる。この項目では実装の別項目は積まない。**テーブルが 3,000 万行より桁違いに大きい環境で、失敗後の遅れが問題になったとき**に、B（または C）を測って再検討する。

### 23.6 確認していないこと

- MySQL 8.0、5.7、5.6、MariaDB。8.4.13 だけを測った。
- 3,000 万行より大きい表、行が大きい表（BLOB）、遅いネットワークや TLS（読み捨ての速度は、ネットワークとサーバーの速度で決まる）。クライアントは Docker のホストから接続した。
- 各条件 1 回の測定のため、ばらつきは見ていない（10% の失敗で `--jobs 2`、InnoDB だけの 8.14 s と、`--jobs 1`、MyISAM ありの 9.46 s の差には意味がないかもしれない）。
- 23.4 の B と C の時間。取り消された接続での `Snapshot.Close` の挙動。
- 実機の確認に使ったテスト（`dump.Run` を呼び、`Options.Writer` を包む）はリポジトリに入れていない（コードを変えない項目のため）。再現は、`b145.big` を `INSERT ... SELECT` で 3,000 万行にし、`Options.Writer` を包んで `big` の N 行目の `Write` で失敗を返し、`Run` が戻るまでと、別接続の `INSERT` が終わるまでを測る。

## 24. Cloudflare D1 向けの出力（`--target d1`）の設計案（B-157）

確認日: 2026-12-06。コードは変えていない。11 節の B-076 の記録で、`--target sqlite` の出力は、ローカルの `wrangler` の D1 には、`BEGIN` / `COMMIT` の拒否と外部キーの常時検査でそのままでは通らず、1 つのファイルにつなぎ、`BEGIN` / `COMMIT` / `PRAGMA foreign_keys` を除き、先頭に `PRAGMA defer_foreign_keys=on` を足せば全行が一致した。これを出力の形として持つ案をここで決める。**決めた形は `--target d1` を `sqlite` とは別に足す**（24.2）。実装は 24.4 の別項目に分ける。

### 24.1 D1 の制限（出典と確認日）

Cloudflare のドキュメントによる。確認日は 2026-12-01 と 2026-12-06（値は同じ）。**実サービス（`--remote`）では試していない**。

| 制限 | 値 | 出典 |
| --- | --- | --- |
| 1 文の長さ | 100,000 バイト | `https://developers.cloudflare.com/d1/platform/limits/` |
| 1 つの文字列・`BLOB`・1 行の大きさ | 2,000,000 バイト | 同上 |
| `wrangler d1 execute --file` のファイルの大きさ | 5 GB（限界の表）、5 GiB（取り込みのページ。R2 のアップロード上限と同じ。超えるときは分ける） | 同上、`https://developers.cloudflare.com/d1/best-practices/import-export-data/` |
| 1 問い合わせの時間 | 30 秒（バッチ全体にかかる） | 限界の表 |
| 1 つのデータベースの大きさ | 10 GB（Workers Paid。増やせない）、500 MB（Free） | 同上 |
| 1 問い合わせの束縛パラメータ | 100 | 同上（出力はリテラルを使うので関係しない） |

- トランザクション: `https://developers.cloudflare.com/d1/sql-api/sql-statements/` は、Worker とその REST API で `BEGIN`、`COMMIT` などを拒否すると書く。`wrangler d1 execute --file` が拒否するかはこのページに無い（B-076 の実測では、ローカルの `wrangler` が拒否した）。
- 外部キー: 同ページは `PRAGMA foreign_keys` を使えるとし、外部キーのページ（`https://developers.cloudflare.com/d1/sql-api/foreign-keys/`）は、既定で検査され、問い合わせや移行の中では変えられないと書く。**2 つの記述は食い違う**（B-076 の実測は後者と合う）。`PRAGMA defer_foreign_keys` は、現在のトランザクションの終わりまで検査を遅らせ、終わりまでに直らなければ `FOREIGN KEY constraint failed` になる。
- ドキュメントの本文はモデルによる要約を通して読んだ。実装の項目で、原文を見直す。

### 24.2 出力の形

| 項目 | `--target sqlite` | `--target d1`（案） |
| --- | --- | --- |
| ファイル | `<db>.00-schema.sql`、`<db>.10-data.<table>.sql` | データベースごとに `<db>.d1.sql` の 1 つ |
| 内容の順 | ファイル名の順に流す | 先頭に `PRAGMA defer_foreign_keys=on;`、スキーマ（`sqlite` と同じ `CREATE TABLE` / `CREATE INDEX` / `CREATE VIEW`）、表ごとの `INSERT`（表名の順） |
| `PRAGMA foreign_keys=OFF;` | 各ファイルの先頭 | 出さない |
| `BEGIN;` / `COMMIT;` | データファイルごと | 出さない |
| `INSERT` の区切り | 行の内容のハッシュ、`--rows-per-insert`、`--max-insert-bytes`（既定 1,048,576。1 文が上限に達した行の後で切る） | ハッシュ、`--rows-per-insert` は同じ。**1 文を 100,000 バイト未満にする**（下記） |
| 1 つの表を複数ファイルに分ける（`--rows-per-file`） | 分ける | **使えない（usage エラー）**。1 ファイル 1 回の実行に収めるため（下記） |

- **ファイルは 1 つ**。B-076 で通ったのは、全体を 1 回で流す形だけだった。ファイルを 1 つずつ流すと、遅延させた外部キーの検査が実行をまたいで残り、`internal error` になった（理由は確かめていない）。1 つにすると、循環した外部キーも入る。名前は、サフィックスで `sqlite` の出力と区別する。`<db>.00-schema.sql` / `<db>.10-data.*.sql` と同じディレクトリに置いても名前が衝突しないが、前回の出力に別の `--target` のファイルが残るときの古いファイルの削除は、実装で `README.md` の「Failure handling」と合わせて確かめる。
- **`INSERT` は 1 文を 100,000 バイト未満にする**。今の区切りは、1 文が `MaxInsertBytes` に達した行の**後**で切るので、1 文は上限を最大 1 行ぶん超える。D1 では、**超えそうな行の前**で切る（この文の長さ = `INSERT INTO ... VALUES\n` + 行の本文 + 区切りの `,\n` / `;\n`。1 行足すと 99,999 バイトを超えるときは、その行から新しい文にする）。切る位置は、行の内容と、前の切れ目からのバイト数だけで決まる（位置や件数では決めない。今の `MaxInsertBytes` と同じ性質）。このため、1 つの行が変わると、次のハッシュによる切れ目まで、上限による切れ目の位置がずれうる。切れ目が変わるのは区切りの `,` / `;` の行だけなので、差分は今と同じ桁に収まると見るが、**測っていない**。
- **1 行だけで 1 文の上限を超える行**（`INSERT` の頭と 1 行で 100,000 バイト以上。`BLOB` は 16 進にするので、元の約 2 倍になる）は、**黙って落とさずエラー**にする。メッセージは、表、列ではなく行のキー（`--replace-unmappable` のエラーと同じ。値のバイトは出さない）と、上限を書く。1 行 2,000,000 バイトの上限は、1 文の上限より大きいので、この行は 1 行だけの `INSERT` でも通らない。どうしても要るときは、`--no-data-table` や `--exclude-table` で表を外すか、マスクで列を変える。D1 の側では、`UPDATE` で値を継ぎ足す別の道があるが、この出力の範囲外。
- **`--rows-per-file`** は、`--target d1` では usage エラーにする（無視はしない）。分けるとファイルごとに別の実行になり、遅延させた検査が通らない。1 ファイルが 5 GiB を超える（表の合計が大きい）ときは、実行の前にエラーにせず、**ログで警告する**（D1 の上限は 10 GB のデータベースの大きさのほうが先に効くので、5 GiB を超える出力は、そもそも復元できない可能性が高い）。
- スキーマの変換（型、外部キー、`CHECK`、ビューの許可リスト、警告）は `sqlite` と同じ writer を使い、同じ警告を出す。D1 が `sqlite` と違う SQLite の版・機能を持つ点（`CHECK` の関数、`PRAGMA` の許可など）は、B-076 では 9 表・2 ビューでしか試していないので、**同じとは言えない**。
- 復元: `wrangler d1 execute <DB> --file <db>.d1.sql`（`--local` で確かめる）。出力の決定性は、`sqlite` と同じく、同じデータなら全バイトが一致する（時刻・乱数・マップの順を混ぜない）。

### 24.3 案の比較

| 案 | 内容 | 採否 |
| --- | --- | --- |
| A: `--target d1` を足す | `sqlite` の writer を基に、24.2 の形にする | **採る**。`sqlite` の復元の保証（`sqlite3`、`modernc`）を変えない |
| B: `sqlite` のオプション（`--sqlite-flavor d1` など） | 既存の出力の形を切り替える | 採らない。`sqlite` のファイル名・構成・`PRAGMA` が変わりうる。README の「Compatibility」の列も分けにくい |
| C: 今の出力を、復元する側で直す（`cat` と `grep -v`） | 利用者が B-076 の手順をする | 採らない。上限を超える `INSERT` は後から直せない。手順を README に書くだけでは決定性・上限の検査を持てない |

### 24.4 実装を分ける案

実装は、案 A で次の 5 つに分ける。1〜4 は B-258（`--target d1` の実装。大きければ `solo:refine` で分ける）、5 は B-259（B-258 に依存）に積んだ。

1. **writer**: `--target d1` の writer（`SQLite` を基にし、`PRAGMA` / `BEGIN` / `COMMIT` を除く）。1 文を 100,000 バイト未満にする区切り（`datafile` の変更。`sqlite` と `mysql` の出力は 1 バイトも変えない）。1 行で上限を超える行のエラー。単体テストは、区切りの境界（99,999 / 100,000 バイト）、1 行で超える行、`--rows-per-file` のエラー、決定性。
2. **1 ファイルへのつなぎ**: `dump` は今、データファイルごとに一時ファイルを書き、最後に差し替える。1 ファイルにするには、(a) 表ごとの一時ファイルを、コミットの前に表名の順につなぐ、(b) `--jobs` のときに表の順序を固定して直列に書く、のどちらかが要る。**(a) を勧める**（`--jobs` の並列を保てる）。つなぎ方、古いファイルの削除、失敗時のファイルの扱いは `README.md` の「Failure handling」と合わせる。
3. **`--rows-per-file` との関係**: usage エラー、`--max-insert-bytes` が 100,000 より大きいときの扱い（小さいほうを採るか、エラーにするか。**案は小さいほう**）をテストと README に書く。
4. **README**: 「D1 output」節（24.2 の形、制限、`wrangler` での復元）、`--target` の説明、Compatibility の表（D1 の行を `--target d1` に。**テストか設計書 11 節の記録の裏が取れたマスだけ「Tested」にする**）、「Failure handling」。
5. **`wrangler` での確認**（B-259）: `task test:integration:d1`（`task test:integration` には含めない）。Docker の node 公式イメージ（glibc の Debian 系。版とダイジェストを `Taskfile.yml` に固定し、Node.js 22.24.0）の中で、`npm install` で入れた `wrangler@4.162.0` を `--local` で動かす（`WRANGLER_SEND_METRICS=false`）。`wrangler@4.162.0` が固定する `workerd` 1.20261113.1 は、仮想アドレス空間が 39 ビットのホストで TCMalloc の `MmapAligned()` に失敗するので、npm の `overrides` で `workerd@1.20261223.1` に上げる。リポジトリには依存を足さず、`package.json` / lockfile も作らない。11 節の `sample_main` に加え、**100,000 バイトに近い `INSERT`、複数の `INSERT` に分かれる表、循環した外部キー**を流し、全行を `sqlite3` の復元と突き合わせる。ローカルの D1 の行は `--persist-to` にできる SQLite ファイルから読む。実サービス（`--remote`）の確認は、アカウントが要るので、利用者の手元での確認とする。

### 24.5 確認していないこと

- **実サービスの D1**（`--remote`）。ローカルの `wrangler` は実装が別で、上限と拒否する文が同じとは限らない。ローカルの `wrangler` 4.162.0（`workerd` 1.20261223.1）では、11 節の `sample_main`、99,999 バイトの `INSERT`、複数の `INSERT` に分かれる表、循環した外部キーを流せた（11 節の B-259）。
- `wrangler d1 execute --file` の 5 GB（5 GiB）と 30 秒の関係（大きい 1 ファイルを 1 回で流して、30 秒に収まるか。ドキュメントの「バッチ全体」の意味）。
- `PRAGMA foreign_keys` についてのドキュメントの食い違い（24.1）。`defer_foreign_keys` が、**1 回の `wrangler d1 execute --file` を 1 つのトランザクションとして扱う**ことは、B-076 の結果（全行一致）から推測しているだけで、ドキュメントで確かめていない。
- 上限による切れ目で、差分の局所性がどれだけ変わるか（24.2）。
- B-076 の実機の確認に使ったスクリプトはリポジトリに入れていない（B-259 の自動テストは `internal/dump/d1_wrangler_test.go`）。

## 25. マスク済みであることを示す目印（B-175）

`--mask-rules` を付けた実行だけ、出力する全ファイル（スキーマ、データ、ビュー、トリガー、ルーチン、イベント、制約。`--target` は問わない）の、ヘッダーの設定（`SET` の群。MySQL 向けは先頭の `\C utf8mb4` を含む）の直後に、1 行のコメントを入れる。付けない実行の出力は 1 バイトも変わらない。

```
-- mysqldance: masked rules=<ルールファイルのバイト列の SHA-256 の先頭 8 バイトの 16 進> salt=<指紋>
```

- 指紋は `HMAC-SHA256(salt, "mysqldance/mask/fingerprint")` の先頭 4 バイトの 16 進。salt が渡されていないときは `salt=none`。時刻と乱数を含まないので、同じ入力なら全ファイルがバイト一致する。
- **目印は秘密を漏らさない。** 指紋は HMAC の出力の 4 バイトだけで、ハッシュから salt は戻せない。salt は 16 バイト以上（`MinSaltLen`）なので、4 バイトの指紋から総当たりで絞れる範囲は残らない。ルールファイルのハッシュも 8 バイトの SHA-256 で、ファイルの中身は戻せない。
- ルールファイルのバイト列は `mask.Parse` が読んだ内容そのまま（コメントの違いでもハッシュは変わる）。`scan_replace` の設定ファイルは含めない。
- 前回の出力が出力先にあるとき、各データベースの前回のスキーマのファイルの先頭の 4096 バイトから目印を探し、今回と違う（前回に目印が無い場合を含む）データベースが 1 つでもあれば、`slog.Warn` を 1 回出す（前回と今回の目印の行を含み、値と salt は含まない）。前回のファイルが無い・読めない、アーカイブ出力のときは比べない。警告は失敗にしない。
- 実装: ライタが `writer.Marked`（`SetMarker`）を実装し、ヘッダーを作る箇所（`datafile.HeaderMarked`、SQLite の `PRAGMA` の後、PostgreSQL の `SET` の後）に入れる。作り手の洗い出しは `internal/writer/marker_test.go`（ライタが実装する全ての種類のファイルに目印があること）で確かめる。

## 26. 文字列の並び順を保つマスクの方式（B-190）

ハッシュ化（`hash_keep_shape`）は並び順を壊すので、`ORDER BY`・範囲検索・`LIKE 'abc%'` の性能や結果が元の DB と変わる。並び順を保つ変換を選べるようにするか、するならどの方式かを決める。コードは変えない。

### 26.1 確かめ方

使い捨ての Go のプログラム（標準ライブラリだけ。リポジトリの外のスクラッチに置き、コミットしない）で、4 つの方式の最小の実装を作り、次を測った。1 コア（linux/arm64、Go 1.26）、鍵は固定、値は乱数（小文字 12〜16 文字、整数は 20 ビット）。

- 同じ入力で同じ出力になるか（決定性）。
- 1 行（新しい値）を足したときに、他の行の出力が変わるか（差分の局所性）。
- 元の順と出力の順の食い違い（`ORDER BY` の結果の差）。
- 時間とメモリ。
- 攻撃者が、列の全体の出力と、元の値の分布（一様と仮定）を知っているときに、元の値をどこまで当てられるか（漏れる情報の目安）。

(c) は Boldyreva らの論文の超幾何分布のサンプリングを実装せず、範囲の分け方を PRF で決める二分法（遅延サンプリング。定義域 2^20 → 値域 2^48。分け目は比例配分の ±25%）で代用した。順序保存と決定性の確認には十分だが、**漏れる量の数字はこの代用の実装のもの**で、論文の方式（分布がより一様に隠れる）の数字ではない。

MySQL の実機での照合順序（`_ci` など）の確認はしていない（26.4）。

### 26.2 結果

| | (a) 先頭 n 文字を残す（`hash_keep_part` の `keep_first`） | (b) 値の集合の順位への写像（2 パス） | (c) 順序保存暗号 | (d) 並び順を保たない（`hash_keep_shape`） |
| --- | --- | --- | --- | --- |
| 決定性 | 満たす（同じデータ・鍵でバイト一致） | 満たす（集合が同じなら） | 満たす（鍵から決まる。2 回の出力が一致） | 満たす |
| 1 行を足したときの変化 | 他の行は変わらない（0） | **他の行が変わる**: 新しい値を 1 つ足すと、10 万値で 83.7%、100 万値で 67.2% の行の出力が変わった | 他の行は変わらない（10 万行に 1 行を足して 0 行） | 他の行は変わらない |
| 元の順との食い違い（無作為の対） | n=1 で 1.9%、n=2 で 0.1%、n=3 で 0.0%（残した部分が同じ値の中の順は壊れる） | 0（全体の順を保つ） | 0（300,000 対で違反 0） | 約 50%（順は無関係） |
| 時間 | 約 0.45 µs / 値（`hash_keep_shape` と同じ） | 100 万値の整列で約 0.8 秒、ほかに全値の読み直し（2 パス目） | 約 9 µs / 値（20 ビットの定義域で、値ごとに HMAC 20 回。約 20 倍） | 約 0.45 µs / 値 |
| メモリ | 値ごとに一定 | 全値を持つ必要がある。実験では整列した文字列のヘッダーだけで 16 バイト / 値（100 万値で 16MB）で、文字列そのものはほかに要る。メモリに収まらなければ `internal/extsort` で外部整列し、重複を除いて順位を付ける（出力は 1 パス目の結果に頼るので、全行を 2 回読む） | 値ごとに一定 | 値ごとに一定 |
| 漏れる情報 | 残した部分そのもの。順位は残した部分の範囲でしか漏れない | **全値の完全な順位**（出力の順位がそのまま元の順位）と、値の重複の数 | 順位の全体と、おおよその分布。実験の攻撃（出力の順位から一様分布の分位に当てる）では、10 万行の全値を定義域の 1% 以内（平均誤差 0.13%）で当てた。等しい値は等しい出力で、頻度も漏れる | 等しい値が等しい出力であることだけ（頻度） |

### 26.3 軸ごとの判断

- **照合順序。** ダンプは主キーなどの列を `CAST(col AS BINARY)` のバイト順で並べる（`internal/mask/orderkey.go`）。(a)(b)(c) が保つのは**バイト順**で、`_ci` や `utf8mb4_0900_ai_ci` の照合順序の順ではない。`a` と `A`、`é` と `e` は照合順序では同じ並びの位置にあるが、バイト順では離れる。バイト順を保つ変換は、バイナリ照合順序の列（`utf8mb4_bin`、`latin1_bin`）にだけ、元の `ORDER BY` と同じ結果を返す。それ以外の列で `ORDER BY` の結果を元と同じにするには、照合順序の重み（`WEIGHT_STRING`）の順を保つ必要があり、サーバーごと・照合順序ごとに実装が要る。この項目では試していない。
- **UNIQUE / 外部キー / 主キー。** (a) は `hash_keep_shape` と同じく 1 対 1 ではない（残さない部分が同じ長さの値どうしで衝突しうる）ので、`UNIQUE` の列には同じ「衝突の検査」の仕組みを使う。(b) は異なる値に異なる順位を与えるので 1 対 1 で、衝突しない。(c) も 1 対 1 にできる（定義域が値域より小さいとき）が、文字列の定義域は大きく、先頭の数バイトだけを写すと、先頭が同じ値が衝突する（実験の 8 バイトの例）。外部キーは、親と子に同じ変換と同じ `domain` を使えば、(a)(c) は値だけで決まるので一致する。(b) は親と子の両方の値を 1 つの集合に入れて順位を付ける必要があり、2 つの表の読み出しを 1 つにまとめる。
- **`INSERT` の区切りと「キーの列の並びは変換後の値の順」（B-171）。** 区切りは行の内容のハッシュで決める（位置や件数ではない）。キーの変換後の値で並べ直す仕組み（B-171）は、(a)(c) をそのまま使える（変換後の値のバイト順に並べる）。(b) は、順位が全体で決まるので、行の内容は、他の行の追加・削除で変わり、**1 行の変更が `INSERT` の区切りと全ファイルの差分に広がる**。(a)(c) は、元の順と変換後の順がほぼ一致するので、並べ直しで行が大きく動かず、差分は小さい。
- **差分の局所性を満たさない方式。** (b) は、新しい値が入るたびに、それより後ろの全ての値の順位が 1 ずつずれる。実験では新しい値 1 つで、67〜84% の行が変わった。同じダンプを Git で管理する用途（このツールの目的）では、1 行の追加が出力全体の差分になる。したがって不採用とする。
- **漏れる情報。** (b) は順位が完全に漏れ、(c) も分布を知る攻撃者にほぼ全部を当てられた。順序保存暗号は、順序を保つ性質のために、順位から値を推定する攻撃（rank matching）が原理的に効く。マスクの目的（元の値を戻せないこと）と反するので、`hash_keep_shape` のように安全とは言えない。(a) は、漏れる範囲が残した文字数で決まり、残した部分は平文で出ることを README に明示できる（`hash_keep_part` が既にそうしている）。

### 26.4 確認していないこと

- 実機の MySQL / MariaDB で、`utf8mb4_0900_ai_ci` などの照合順序の列に、バイト順を保つ変換をしたときの `ORDER BY` の結果の違い（26.3 は照合順序の定義と `orderkey.go` からの推論）。
- (c) の Boldyreva らの方式そのものの、漏れる量と速さ（代用の実装で測った）。論文の方式は、超幾何分布のサンプリングが要り、1 値あたりの時間は代用より大きいと見込まれる（確かめていない）。
- 文字列の (c)。実験は整数の定義域だけ。文字列は、バイト列を大きな整数とみなす実装が要り、先頭の数バイトの外は順序が保てない（26.3）。
- 検索の性能（インデックスの使われ方）の計測。

### 26.5 結論

**新しい方式は実装しない（対応しない）。**

- (d) 並び順を保たない `hash_keep_shape` が、既定のまま。
- (a) は、`hash_keep_part` の `keep_first`（B-174）で既にできる。`keep_first: n` なら、長さ n 以下の接頭辞の `LIKE 'abc%'` は、出力でも同じ接頭辞で同じ行を選べる（残した部分が平文のため）。n より長い接頭辞や、残した部分より後ろの順は保てない（食い違いの表）。漏れる情報は README の `hash_keep_part` の「残した部分は平文で出る」が既に書いている。ここに足すものはない。
- (b) は、差分の局所性を満たさない（26.3）ので、不採用。
- (c) は、漏れる情報が大きく（26.3）、マスクの目的と合わない。決定性は満たすが、不採用。順序を保つ必要がある利用者は、元の DB の列の並びに頼らず、利用側で並び順の列（連番など）を別に持つ。

実装の項目は積まない。今後、特定の用途（バイナリ照合順序の列で `ORDER BY` を元と同じにしたい、など）が出たときは、その用途と、漏れてよい範囲を決めてから、(c) か別の方式を比べ直す。

## 27. UUID・ULID の形式を保つ変換（B-191）

`hash_uuid` と `hash_ulid` を足した（`internal/mask/uuid.go`）。どちらも `HMAC-SHA256(key, 16 バイト)` の先頭 16 バイトから出力を作る。鍵は `DeriveDomainKey(salt, 名前, 1, domain)`（`hash_keep_shape` と同じ導き方）。

### 27.1 決めたこと

- **ハッシュの入力は文字ではなく 16 バイト。** 同じ UUID は `CHAR(36)`・`CHAR(32)`・`BINARY(16)`、大文字・小文字のどれでも同じ出力（のバイト列）になる。文字列の列と `BINARY(16)` の列の間で値を突き合わせる用途を壊さない。外部キーの両側は、規則・引数・`domain` が同じときだけ許す（既存の変換と同じ）。
- **UUID。** バージョン（13 桁目）とバリアントの上位 2 ビット（17 桁目の上位 2 ビット）だけを元の値から残し、残りの 122 ビットを置き換える。v1 / v2 / v6 / v7 の時刻は残らない。バリアントが `10xx` でない値（nil UUID を含む）はエラー。バージョンの桁は検査しない（RFC 9562 の 1〜8 以外でも、バリアントが正しければ通す）。`BINARY(16)` は標準のバイト順だけを扱う。`UUID_TO_BIN(x, 1)` のように時刻の並びを入れ替えた形は、バリアントの位置が合わず、エラーになるか（偶然合えば）別の値の形で置き換わる。
- **ULID。** 128 ビットのうち先頭 48 ビット（時刻）は、文字の形ではちょうど先頭 10 文字になる。`keep_time: true` ではそこを残し、残り 80 ビットを置き換える。`false`（既定）では全部を置き換える。文字の列は、先頭の文字が `7` 以下であること、Crockford の文字（`I`・`L`・`O`・`U` を除く）だけであることを検査する。
- **大文字・小文字。** 両方の文字が混じる値は、置き換えた文字がどちらにも合わせられないのでエラー。文字がない（数字だけの）値は、UUID は小文字、ULID は大文字で出す。
- **列の幅。** `CHAR(36)`・`CHAR(32)`・`BINARY(16)`（UUID）、`CHAR(26)`・`BINARY(16)`（ULID）以外は、カタログの `COLUMN_TYPE` を見て、ダンプの前にエラーにする。`VARBINARY`・`VARCHAR`・`JSON` は型の検査で落ちる。`paths` の中では使えない（`BuildLeaf` が無い）。
- **キーの列の並び順（`BINARY(16)` を主キーにしたとき）。** `BINARY` を並び順のキーに許すように広げるかは、広げない、と決めた。`orderkey.go` の並べ替えは、文字と整数の列だけをバイト順・数値順で比べる。バイト列の列を足すには、比較のコード、SQLite・PostgreSQL 向けの出力の並びの確認、`hash_bytes`（B-189）の同じ制限の見直しが要り、この項目の範囲を超える。`BINARY(16)` を主キーにして `hash_uuid` を使う場合、`UNIQUE` の検査は使えるが、主キーが並び順のキー（NOT NULL の一意キーのうち最初のもの）になる表では、`checkSortable` が `hash_bytes` と同じ文面でダンプの前に拒否する。並び順のキーが別の列（連番など）なら、`BINARY(16)` の主キーに使える。
- **漏れる情報。** UUID はバージョンとバリアント、ULID の `keep_time: true` は時刻（ミリ秒）と、時刻順の並びが漏れる。

### 27.2 確認していないこと

- 実機の MySQL 以外（MariaDB の `UUID` 型、PostgreSQL の `uuid` 型）の列への出力。対象は `CHAR` と `BINARY` だけで、`UUID` 型の列は対象外。
- `BINARY(16)` を並び順のキーに許したときの、サーバーの並びとの一致（広げなかった）。
