# PKI-Portal Backend

This project contains all backend services required for running a self-service PKI-Protal providing a middleware between GEANT-TCS sectigo and the endusers. All APIs, the enduser facing ones as well as the internal services, are built with [Connect](https://connectrpc.com/) (connect-go v2). The internal services are communicating with sectigo and other services like the DNS backend.

![](docs/overview.png)

## Prerequirements

At the moment the setup is a little complex and requires some manual steps and interaction. Feel free to provide some optimizations and improvments. In the best case you run the complete setup in an existing k8s cluster and adapt the deployment located [here](https://github.com/hm-edu/infrastructure/tree/main/clusters/production/portal). Otherwise, you can run the setup using a local docker engine or even running single exectuables on bare metal.

### Docker Deployment

The docker deployment is the easiest way to get started. It requires a running docker engine and docker-compose. The docker-compose file is located inside this repository. 

Before getting started you must configure at least your own sectigo credentials and set the organization ID for ssl and smime certificates.

```bash
cp .env.example .env
vim .env
```

Afterwards you can start the whole setup using the following command:

```bash
docker-compose up -d
```

For a more sophisticated setup you can of cource configure the docker-compose file to your needs and define other values and parameters.


## Public APIs

The enduser facing APIs (used by the [frontend](https://github.com/hm-edu/pki-portal-frontend)) are defined in `backend/common/proto/portal/v1` and are served by the three `*-rest-interface` services on their public HTTP port (`--port`, default `8080`):

| Service                                     | Served by               | Required scope |
|---------------------------------------------|-------------------------|----------------|
| `portal.v1.DomainsService`                  | `domain-rest-interface` | `Domains`      |
| `portal.v1.EabService`                      | `eab-rest-interface`    | `EAB`          |
| `portal.v1.SslService`, `portal.v1.SmimeService` | `pki-rest-interface` | `Certificates` |
| `portal.v1.UserService`                     | all of them             | -              |

Every call requires an OAuth2 access token (`Authorization: Bearer ...`). As Connect speaks plain HTTP with JSON payloads, no special client is required:

```bash
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d '{"fqdn": "www.example.edu"}' https://domain.api.example.edu/portal.v1.DomainsService/CreateDomain
```

Errors are returned as [Connect errors](https://connectrpc.com/docs/protocol#error-end-stream), e.g. `{"code": "already_exists", "message": "Domain already exists"}`. gRPC and gRPC-Web clients work as well. The former REST endpoints and the Swagger/OpenAPI documents are gone; the proto files are the API description now.

Issuing a server certificate may take several minutes. `SslService.IssueCertificate` blocks until the certificate is issued, which is handy for scripts. Interactive clients like the frontend use `RequestCertificate`, which returns a transaction id, and poll `CollectCertificate` with it every few seconds until it returns the certificate. For this, `pki-rest-interface` must be allowed to call `/pkiService.SSLService/CollectCertificate` of the `pki-service` (see the Istio `AuthorizationPolicy`).

The requests are validated against the rules annotated in the proto files ([protovalidate](https://protovalidate.com/)), e.g. the FQDN of a new domain or the comment of an EAB key. Invalid requests fail with the code `invalid_argument`; the violated rules are attached to the error as a `buf.validate.Violations` detail. The frontend evaluates the same rules before calling the API.

In addition, `GET /healthz` and `GET /readyz` are served on the same port for probes.

The Go code is generated into `backend/common/gen` using [buf](https://buf.build); run `go generate ./...` inside `backend/common` after changing the proto files. No tools need to be installed for this.

## Internal APIs

The services talk to each other using [Connect](https://connectrpc.com/). The messages, handlers and clients of these internal APIs are defined in [hm-edu/portal-apis](https://github.com/hm-edu/portal-apis) (packages `portal-apis` and `portal-apis/portalapisconnect`), which is also used by the [ACME service](https://github.com/hm-edu/pki-acme-service). The shared server and client setup lives in `backend/common/rpc`.

Every server is reachable using the Connect, the gRPC and the gRPC-Web protocol on the port configured by `--grpc-port` and provides the gRPC health checking and reflection APIs. So existing gRPC clients and tools like `grpc_health_probe` or `grpcurl` keep working, and the APIs can also be called using plain HTTP:

```bash
curl -H 'Content-Type: application/json' -d '{"domains": ["example.edu"]}' http://localhost:8081/domainService.DomainService/CheckRegistration
```

The clients still use the gRPC protocol on the wire (see `rpc.NewClient`), so they are able to call services that have not been migrated yet.

## ACME account key

If the `pki-service` issues certificates using ACME (`--ssl_ca letsencrypt`), its account key is stored at `--acme_account_key`. New keys are ECDSA P-384 keys. An existing key of another type is replaced on startup: the service asks the CA to change the key of the account ([RFC 8555, section 7.3.5](https://www.rfc-editor.org/rfc/rfc8555.html#section-7.3.5)), so the account itself is kept. While doing so, the new key is stored next to the old one (`<key>.new`) and replaces it once the CA accepted it; an interrupted change is completed on the next start. Therefore the directory of the key must be writable, and the file should be part of your backups.

## Manual Actions

The most use cases can be fulfilled be the webfrontend, but there are some edge-cases that require manual interaction with the Database it self.

### Permitting wildcard certificates or IPv4 addresses

By default users are not allowed to create wildcard hosts or IPv4 entries. Some rare applications like the ezProxy or k8s require the creation of wildcard certificates. Also, implementing DoT, DoH and ADD-DDR requires certificates containing a IPv4 address. At the time of writing this can be realized by adding the according records directly to the database.

Therefor, you must have a psql shell for the database `domain` and must execute the following statement. Please replace the fqdn and the owner accordingly to your setup.

```
domain=# insert into domains(create_time, update_time, fqdn, owner, approved) values (now(),now(), '*.kube.cs.hm.edu', 'florian.ritterhoff@hm.edu', True);
```

Please keep in mind, that creating wildcard certificates using ACME requires solving DNS challenges!