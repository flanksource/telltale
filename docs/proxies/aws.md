---
description: Record what the AWS CLI or an AWS SDK asks AWS to do, and find the permissions that a command needs.
---

# Record AWS calls

This records what the AWS CLI, or an application that uses an AWS SDK, asks AWS to do.

```sh
telltale run http_proxy --mode mitm -- aws sts get-caller-identity
```

```text
http_proxy #1 aws GetCallerIdentity / 200 OK 865ms
```

Signatures stay valid, because Telltale passes requests on unchanged. The AWS CLI and most SDKs read the certificate from `AWS_CA_BUNDLE`, which Telltale sets. For Go and Java programs, see [Trust the certificate](/proxies/http#trust-the-certificate).

## What is recorded

| Field | Example |
| --- | --- |
| `protocol` | `s3` for S3, and `aws` for the others |
| `operation` | `GetCallerIdentity`, `ListTables`, or `PutObject` |
| `decoded.service` and `decoded.region` | `dynamodb` and `eu-west-1` |
| `decoded.bucket` and `decoded.objectKey` | For S3 |
| `decoded.errorCode` | `AccessDenied` |
| `decoded.requestId` | The ID that AWS support asks for |

Telltale takes the service from the address or the signature, so custom addresses are recognized too. Some services put the operation only in the path. For those, look at the method and path.

Signatures, session tokens, and the `Authorization` header are blanked, in presigned URLs too. Bodies are recorded: a call to Secrets Manager, or for new credentials, has secrets in its answer. Use `--bodies 0` to leave out all bodies.

## Find the permissions that a command needs

The operations show which AWS permissions a command uses:

```sh
telltale run http_proxy --mode mitm --bodies 0 --hosts '*.amazonaws.com' -- terraform plan
telltale records http_proxy --json
```

Operation names are usually, but not always, the same as IAM actions. For example, `ListObjectsV2` needs `s3:ListBucket`.

## Credentials

Telltale **can't** [keep AWS credentials away from a program](/proxies/credentials), as it can for GitHub, AI services, and Kubernetes. AWS requests are signed with the credential, and the proxy doesn't sign them again.

Give the program its own short-lived, limited role instead, such as an IAM role for its Kubernetes service account, or GitHub Actions' sign-in to AWS.

## Without a proxy

| You want | Use |
| --- | --- |
| CloudWatch logs | [logs](/traces/logs) |
| CloudWatch metrics | [query](/traces/query) |
