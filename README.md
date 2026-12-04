# Nomoporator
Nomoporator is a GitOps operator for Hashicorp Nomad.

## How to use

### Setting up Nomoporator

#### Environment variables
It's also possible configure Nomoporator via environment variables by setting them like this:
```
NOMAD_ADDR - Required to overide the default of http://127.0.0.1:4646.
NOMAD_TOKEN - Required with ACLs enabled.
NOMAD_CACERT - Required with TLS enabled.
NOMAD_CLIENT_CERT - Required with TLS enabled.
NOMAD_CLIENT_KEY - Required with TLS enabled.
```

### Bootstrapping using a local path

> Get help with `./nomoporator bootstrap fs -h`

```
Bootstrap Nomad using a local path

Usage:
  nomoperator bootstrap fs [path] [flags]

Flags:
      --base-dir string         Path to the base directory (default "./")
      --delete                  Enable deletion of unmanaged variables and items
      --deregister-volumes      deregister managed CSI volumes absent from the desired state (never deletes storage)
  -h, --help                    help for fs
      --namespace-path string   namespace glob pattern relative to the base-dir (empty disables namespace management)
      --path string             glob pattern relative to the base-dir (default "**/*.hcl")
      --var-path string         var glob pattern relative to the base-dir (default "**/*.vars.yml")
      --volume-path string      CSI volume glob pattern relative to the base-dir (empty disables volume management)
      --volume-prefix string    ownership prefix for managed CSI volumes (default: <operator-id>-; empty disables the check)
      --watch                   Enable watch mode (default true)

Global Flags:
  -a, --address string       Address of the Nomad server
  -o, --operator-id string   Marker for jobs, variables and namespaces managed by this operator (default "nomoporator")
```

Use it like this:
```
./nomoperator bootstrap fs --base-dir /path/to/base/dir --path jobs/*.nomad
```

### Bootstrapping using a git repository

> Get help with `./nomoporator bootstrap git -h`

```
Bootstrap Nomad using a git repository

Usage:
  nomoperator bootstrap git [git repo] [flags]

Flags:
      --branch string                  git branch (default "main")
      --delete                         Enable deletion of unmanaged variables and items
      --deregister-volumes             deregister managed CSI volumes absent from the desired state (never deletes storage)
  -h, --help                           help for git
      --namespace-path string          namespace glob pattern relative to the repository root (empty disables namespace management)
      --password string                SSH private key password
      --path string                    glob pattern relative to the repository root (default "**/*.hcl")
      --ssh-insecure-ignore-host-key   Ignore insecure SSH host key
      --ssh-key string                 SSH private key
      --url string                     git repository URL
      --username string                SSH username (default "git")
      --var-path string                var glob pattern relative to the repository root (default "**/*.vars.yml")
      --volume-path string             CSI volume glob pattern relative to the repository root (empty disables volume management)
      --volume-prefix string           ownership prefix for managed CSI volumes (default: <operator-id>-; empty disables the check)
      --watch                          Enable watch mode (default true)

Global Flags:
  -a, --address string       Address of the Nomad server
  -o, --operator-id string   Marker for jobs, variables and namespaces managed by this operator (default "nomoporator")
```

Use it like this:
```
./nomoperator bootstrap git --url https://github.com/jonasvinther/nomad-state.git --path jobs/*.nomad --branch main
```

The `--operator-id` (`-o`) flag sets the value stored in the `nomoperator` job metadata and used as the variable marker key. Two operators using different ids can coexist on the same cluster.

## Run as Nomad job
```yaml
job "nomoperator" {
  datacenters = ["dc1"]
  group "nomoperator" {
    count = 1
    task "nomoperator" {
      driver = "exec"
      config {
        command = "nomoperator"
        args    = ["bootstrap", "git", "--url", "https://github.com/jonasvinther/nomad-state.git", "--branch", "main", "--path", "jobs/*.nomad"]
      }
      artifact {
        source      = "https://github.com/jonasvinther/nomad-gitops-operator/releases/download/v0.0.2/nomad-gitops-operator_0.0.2_linux_amd64.tar.gz"
        destination = "local"
        mode        = "any"
      }
    }
  }
}
```

## SSH

You can use SSH keys to connect to a private git repository.

* Generate a public and private key

```bash
ssh-keygen -t ed25519 -C "nomoperator" -f "nomoperatordeploykey" -N ""
```

If you would like to set password remove `-N ""` and enter the password. Make sure to set `--username sshusername ` and `--pasword sshpassword` when running nomoperator.

* Configure the server git repository with public key

* Generate `known_hosts` for the git server in `/path_to/known_hosts` which is accessible via nomoperator.

```bash
ssh-keyscan -t ed25519 github.com
```

If your git server uses non started port use the `-p` flag.

```bash
ssh-keyscan -t ed25519 -p 2222 mygitserver.com
```

If you would like to avoid using hosts files you can set `--ssh-insecure-ignore-host-key=true`. This is highly discouraged due to security risks.

* Run as nomad job

```yaml
job "nomoperator" {
  datacenters = ["dc1"]
  group "nomoperator" {
    count = 1
    task "nomoperator" {
      driver = "exec"
      env {
        SSH_KNOWN_HOSTS = "/path_to/known_hosts"
        SSH_KEY = <<EOF
-----BEGIN OPENSSH PRIVATE KEY-----
......
-----END OPENSSH PRIVATE KEY-----
EOF

      }
      config {
        command = "nomoperator"
        args    = ["bootstrap", "git", "--url", "git@github.com:jonasvinther/nomad-state.git", "--branch", "main", "--path", "/prod-env", "--username", "git", "--password", "", "--ssh-key", "$SSH_KEY"]
      }
      artifact {
        source      = "https://github.com/jonasvinther/nomad-gitops-operator/releases/download/v0.0.2/nomad-gitops-operator_0.0.2_linux_amd64.tar.gz"
        destination = "local"
        mode        = "any"
      }
    }
  }
}
```

## Variables

Variables are yml files. All keys and values in items should be of type string. `namespace` is optional and defaults to `default`. A file can contain multiple variables separated by `---`. A variable is only updated when its items or operator marker differ from the current state.

```yaml
namespace: default
path: nomad/jobs/jobname
items:
  key1: "value1"
  key2: "value2"
---
path: nomad/jobs/other
items:
  key3: "value3"
```

## Namespaces

Namespace management is opt-in: pass `--namespace-path` with a glob (for example `--namespace-path 'namespaces/*.namespace.yml'`). When the flag is empty, the operator never lists, applies or deletes namespaces. The glob follows the same rules as jobs/variables (`**` is a single path segment, not recursive), so a flat directory is recommended.

Files support multiple documents separated by `---`:

```yaml
name: team-a
description: Team A workloads
meta:
  owner: platform
capabilities:
  enabled_task_drivers: [docker, exec]
node_pool_config:
  default: default
  allowed: [default, batch]
---
name: team-b
description: Team B workloads
```

The operator adds `meta.nomoperator = <operator-id>` to mark namespaces it owns. A namespace carrying that marker and absent from the desired files is deleted automatically; `default` is never deleted. Namespaces are applied before jobs and variables, and pruned after them, so the operator's own jobs/variables are removed first. A namespace is only re-registered when its spec or ownership marker differs from the current state, so watch mode does not rewrite unchanged namespaces every cycle.

If Nomad refuses to delete a namespace because it still contains unmanaged jobs, allocations, variables, volumes or quotas, the operator logs a warning and retries on the next reconcile. If the glob matches no file at all, pruning is skipped with a warning (protects against a typo or a wrong base directory).

Namespace create/update/delete requires a Nomad **management** token (the namespace RPCs reject non-management ACLs), and registration replaces the whole namespace spec: fields omitted from the YAML are reset to their zero value.

## CSI volumes

CSI volume management is opt-in via `--volume-path` (empty by default). Only CSI volumes are supported; dynamic host volumes are not managed.

```yaml
id: nomoporator-data
name: data
external_id: vol-0123456789
namespace: default
plugin_id: aws-ebs
capabilities:
  - access_mode: single-node-writer
    attachment_mode: file-system
mount_options:
  fs_type: ext4
parameters:
  type: gp3          # sent to the provider at CreateVolume time
context:
  server: 10.0.0.1   # passed to the plugin at mount time (NSFile, etc.)
  share: /export/data
```

`parameters` are used by the storage provider when creating a volume; `context` is what Nomad passes to the plugin at `NodeStageVolume`/`NodePublishVolume`. Plugins such as NSFile expect their mount attributes (`server`, `share`, …) in `context`, not in `parameters`.

When a manifest volume is absent from Nomad, the operator tries to create it through the plugin (`capacity_min` and `capacity_max` are in bytes). If the plugin cannot provision (for example NSFile, which only mounts pre-existing exports), it logs a warning and falls back to `Register`:

```yaml
id: nomoporator-data
plugin_id: aws-ebs
capacity_min: 10737418240
capacity_max: 10737418240
capabilities:
  - access_mode: single-node-writer
    attachment_mode: file-system
```

An existing volume is compared and updated with `Register`. Pruning never deletes the underlying storage.

The operator only manages volumes whose ID starts with the volume prefix; a manifest with another prefix fails the reconcile. The prefix defaults to `<operator-id>-` (for example `nomoporator-`) and can be set independently with `--volume-prefix`. Passing an empty prefix (`--volume-prefix=`) disables the ownership check, so every CSI volume is considered managed — combine it with `--deregister-volumes` only if that is really intended.

Manifests are applied after namespaces and before variables/jobs, and a volume is only re-registered when its spec differs from the current state. `--deregister-volumes` (disabled by default) deregisters managed (prefixed) volumes absent from the desired state. It calls `Deregister` only and never the physical delete endpoint. Removing the last volume manifest (glob matching no file) deregisters every managed volume, so enable this flag deliberately. A volume still in use fails with a warning and is retried next cycle.

Immutable fields (`name`, `external_id`, `plugin_id`) cannot be updated in place: Nomad rejects the register and the operator logs the error until the volume is deregistered and registered again manually.
