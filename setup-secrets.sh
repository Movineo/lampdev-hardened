#!/bin/bash
set -euo pipefail
umask 077

GENERATED_FILE="/root/lamp-secrets-generated.txt"
PAYGUARD_SECRETS_DIR="/etc/payguard/secrets"

install -d -m 0700 "$PAYGUARD_SECRETS_DIR"
touch "$GENERATED_FILE"
chmod 0600 "$GENERATED_FILE"

secret_exists() {
    podman secret inspect "$1" >/dev/null 2>&1
}

create_database_secret() {
    local name="$1"
    local label="$2"
    if secret_exists "$name"; then
        return
    fi

    local value
    value="$(head -c 32 /dev/urandom | base64 | tr -d '\n')"
    printf '%s' "$value" | podman secret create "$name" - >/dev/null
    printf '%s=%s\n' "$label" "$value" >> "$GENERATED_FILE"
    unset value
}

create_generated_payguard_secret() {
    local name="$1"
    local encoding="$2"
    local path="$PAYGUARD_SECRETS_DIR/$name"
    if secret_exists "$name"; then
        return
    fi

    if [[ ! -s "$path" ]]; then
        local temporary
        temporary="$(mktemp "$PAYGUARD_SECRETS_DIR/.secret.XXXXXX")"
        if [[ "$encoding" == "base64" ]]; then
            head -c 32 /dev/urandom | base64 | tr -d '\n' > "$temporary"
        else
            od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > "$temporary"
        fi
        chmod 0600 "$temporary"
        mv "$temporary" "$path"
    fi
    chmod 0600 "$path"
    podman secret create "$name" "$path" >/dev/null
}

create_operator_secret() {
    local name="$1"
    local path="$PAYGUARD_SECRETS_DIR/$name"
    if secret_exists "$name"; then
        return
    fi
    if [[ ! -s "$path" ]]; then
        printf 'WARNING: %s is not installed; Payguard will not start until an operator provisions it.\n' "$path" >&2
        return
    fi
    chmod 0600 "$path"
    podman secret create "$name" "$path" >/dev/null
}

create_database_secret mariadb_root_password MARIADB_ROOT_PASSWORD
create_database_secret mariadb_app_password MARIADB_APP_PASSWORD

create_operator_secret daraja-consumer-key
create_operator_secret daraja-consumer-secret
create_operator_secret daraja-passkey

create_generated_payguard_secret payguard-encryption-key base64
create_generated_payguard_secret payguard-msisdn-hmac-key hex
create_generated_payguard_secret payguard-api-bearer-token hex
create_generated_payguard_secret payguard-callback-token hex

printf 'Podman secrets are provisioned. Generated database passwords are stored in %s.\n' "$GENERATED_FILE"
