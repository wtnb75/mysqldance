package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"

	"mysqldance/internal/source"
)

// readFlags are the flags that the subcommands which only read (scan-k, scan,
// check) share: the connection, the tables left out, the lock and the log.
type readFlags struct {
	host, user, socket, passwordFile, defaultsFile string
	sslMode, sslCA, tlsMinVersion                  string
	tlsLegacyCiphers                               bool
	logLevel, logFormat                            string
	noLock                                         bool
	port                                           int
	excludeTables                                  stringList
}

// register adds the flags to fs.
func (f *readFlags) register(fs *flag.FlagSet) {
	f.registerConn(fs)
	fs.Var(&f.excludeTables, "exclude-table", "")
	fs.BoolVar(&f.noLock, "no-lock", false, "")
}

// registerConn adds only the flags of the connection and of the log. check uses
// it, and adds --no-lock and --jobs itself: the flags of the tables come with
// the checks that use them.
func (f *readFlags) registerConn(fs *flag.FlagSet) {
	fs.StringVar(&f.host, "h", "127.0.0.1", "")
	fs.StringVar(&f.host, "host", "127.0.0.1", "")
	fs.IntVar(&f.port, "P", 3306, "")
	fs.IntVar(&f.port, "port", 3306, "")
	fs.StringVar(&f.user, "u", "", "")
	fs.StringVar(&f.user, "user", "", "")
	fs.StringVar(&f.socket, "socket", "", "")
	fs.StringVar(&f.passwordFile, "password-file", "", "")
	fs.StringVar(&f.defaultsFile, "defaults-file", "", "")
	fs.StringVar(&f.sslMode, "ssl-mode", source.SSLPreferred, "")
	fs.StringVar(&f.sslCA, "ssl-ca", "", "")
	fs.StringVar(&f.tlsMinVersion, "tls-min-version", "", "")
	fs.BoolVar(&f.tlsLegacyCiphers, "tls-legacy-ciphers", false, "")
	fs.StringVar(&f.logLevel, "log-level", "info", "")
	fs.StringVar(&f.logFormat, "log-format", "text", "")
}

// resolve checks the flags and returns the connection settings and the logger.
// A wrong flag is reported through usage, which returns the usage error.
func (f *readFlags) resolve(fs *flag.FlagSet, getenv func(string) string, stderr io.Writer, usage func(format string, a ...any) error) (source.Config, *slog.Logger, error) {
	defaults, err := applyDefaultsFile(fs, f.defaultsFile, connTargets{host: &f.host, port: &f.port, user: &f.user, socket: &f.socket})
	if err != nil {
		return source.Config{}, nil, err
	}
	if f.port <= 0 || f.port > 65535 {
		return source.Config{}, nil, usage("--port must be between 1 and 65535")
	}
	cfg := source.Config{
		Host: f.host, Port: f.port, Socket: f.socket, User: f.user,
		SSLMode: f.sslMode, SSLCA: f.sslCA, NoLock: f.noLock, Jobs: 1,
		TLSMinVersion: f.tlsMinVersion, TLSLegacyCiphers: f.tlsLegacyCiphers,
		LockTimeout: source.DefaultLockTimeout, ConnectTimeout: source.DefaultConnectTimeout,
	}
	if err := cfg.ValidateSSL(); err != nil {
		return source.Config{}, nil, usage("%v", err)
	}
	logger, err := newLogger(stderr, f.logLevel, f.logFormat)
	if err != nil {
		return source.Config{}, nil, usage("%v", err)
	}
	for _, spec := range f.excludeTables {
		if _, _, err := source.SplitTableSpec(spec); err != nil {
			return source.Config{}, nil, usage("--exclude-table: %v", err)
		}
	}
	if defaults.warn != "" {
		logger.Warn(defaults.warn)
	}
	if cfg.Password, err = loadPassword(f.passwordFile, defaults.password, getenv, logger); err != nil {
		return source.Config{}, nil, err
	}
	return cfg, logger, nil
}

// usageFunc returns the usage reporter of a subcommand: it prints the message
// and the usage text, and returns errUsage.
func usageFunc(name string, fs *flag.FlagSet, stderr io.Writer) func(format string, a ...any) error {
	return func(format string, a ...any) error {
		_, _ = fmt.Fprintf(stderr, "mysqldance "+name+": "+format+"\n", a...)
		fs.Usage()
		return errUsage
	}
}
