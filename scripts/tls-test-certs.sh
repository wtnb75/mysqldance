#!/bin/sh
# Writes a throwaway CA and a server certificate for the TLS integration tests
# into the directory given as $1. The keys are world-readable on purpose, so the
# mysql user in the container can read the copied files.
set -eu

dir=$1
mkdir -p "$dir"
cd "$dir"
# The yaSSL of MySQL 5.5 reads only the traditional "RSA PRIVATE KEY" form.
openssl genrsa -traditional -out ca-key.pem 2048
openssl req -new -x509 -key ca-key.pem -sha256 -days 2 -subj /CN=mysqldance-test-ca -out ca.pem
openssl genrsa -traditional -out server-key.pem 2048
openssl req -new -key server-key.pem -subj /CN=mysqldance-test-server -out server.csr
openssl x509 -req -in server.csr -CA ca.pem -CAkey ca-key.pem -set_serial 2 -sha256 -days 2 -out server-cert.pem
chmod 755 .
chmod 644 ./*.pem
