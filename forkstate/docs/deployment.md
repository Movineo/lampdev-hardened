# Payguard deployment

Payguard runs as a container on `lamp.network`; Apache proxies `/v1/` and
`/webhooks/` to it. The API port is not published directly on the host.

## Build and install

From the repository root, run `./build-bootc.sh`. It builds the Go application
image, saves it into the bootc build context, and then builds the bootc image.
The bootc image includes the Quadlet, the default fail-closed result-code table,
and a systemd unit that loads the Payguard image before its container starts.

The build requires Podman, network access to the Go and UBI image registries,
and valid Red Hat build registration configured by `Containerfile.bootc`.

## Provisioning

Before enabling production payments:

1. Install the Safaricom-issued consumer key, consumer secret, and passkey as
   root-owned files under `/etc/payguard/secrets/` using those exact filenames.
   `setup-secrets.sh` deliberately does not generate provider credentials.
   If an earlier version created Podman secrets from random placeholder
   credentials, remove only the three provider secrets after installing the
   real files, then rerun the setup service:
   `podman secret rm daraja-consumer-key daraja-consumer-secret daraja-passkey`.
2. Run `systemctl restart lamp-secrets.service`. It creates Podman secrets for
   those files plus random local encryption, HMAC, API bearer, and callback
   tokens. Generated MariaDB credentials remain in
   `/root/lamp-secrets-generated.txt`.
3. Copy `/etc/payguard/payguard.env.example` to `/etc/payguard/payguard.env`
   and set a valid shortcode, transaction type, account reference, operator
   principal, and public HTTPS callback URL. The callback URL path must contain
   the generated value in
   `/etc/payguard/secrets/payguard-callback-token`.
4. Set `DARAJA_ENVIRONMENT=sandbox` for testing. Change it to `production` only
   after Safaricom has issued production credentials and the merchant is
   approved. Protect the environment file as root-owned and mode `0600`.
5. Start the service with `systemctl start payguard.service`; inspect
   `systemctl status payguard.service` and `journalctl -u payguard.service`.

The sample disables callback source-IP filtering because Apache is the network
peer seen by the application. In that configuration, publish the callback
through an HTTPS-terminating trusted edge only. The secret callback path is an
additional intake control, not a Safaricom signature; callback data still
cannot confirm a payment and must be verified independently. Do not expose the
container port outside `lamp.network`.

## Release gates

The repository does not include verified Safaricom production response
fixtures, a real sandbox success trace, production credentials, or a managed
TLS certificate/reverse proxy configuration. Verify OAuth, STK Push, STK
Query, callback delivery, and the external HTTPS route in an authorized
Safaricom sandbox before any live use. Do not treat the simulator or successful
unit tests as provider validation.

The React console is not yet embedded or served by Payguard, and its component,
browser, and accessibility test phases remain incomplete. The backend/API
container can be deployed for controlled integration testing, but the complete
operator-console product is not a production release until those items and the
provider evidence above are complete.
