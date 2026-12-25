# NATS for AEGIS

Factories learn that a stage finished from run events on NATS. The gateway only
acts on them when the URL is `tls://` **and** carries a user, so that nobody else
on the network can forge a result. On a plaintext bus every factory stage times
out, and the gateway logs `WARNING F16 run-event tap DISABLED`.

## Set up

```sh
deploy/nats/gen-certs.sh /etc/nats/tls nats.internal
NATS_PASSWORD=... nats-server -c deploy/nats/nats-server.conf
```

Keep `ca-key.pem` off the server once the certificate is issued.

| Process | Environment |
|---|---|
| Gateway | `AEGIS_NATS_URL=tls://aegis:<password>@nats.internal:4222`, `SSL_CERT_FILE` |
| Node | the same `AEGIS_NATS_URL`, `NODE_EXTRA_CA_CERTS=/path/to/ca.pem` |

`SSL_CERT_FILE` replaces Go's default CA file. If the gateway also calls public
services, point it at a bundle holding the system CAs plus `ca.pem`.

Percent-encode `@ : / ? #` if the password contains them.

## Local development without TLS

Start the gateway with `AEGIS_DEV_AUTH=1` and
`AEGIS_DEV_ALLOW_PLAINTEXT_TAP=1`. Anyone who can reach that NATS server can
then forge stage results, so never use it on a shared network.
