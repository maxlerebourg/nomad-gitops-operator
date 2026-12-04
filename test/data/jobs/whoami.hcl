job "whoami" {
  datacenters = ["dc2"]
  namespace   = "dc2"
  type        = "service"


  group "whoami" {
    count = 1

    volume "test-data" {
      type      = "csi"
      read_only = false

      # nfs
      source          = "nomo-test"
      access_mode     = "multi-node-multi-writer"
      attachment_mode = "file-system"
    }

    network {
      port "http" {
        to = 80
      }
    }

    service {
      name     = "whoami"
      port     = "http"
      provider = "nomad"
    }

    task "whoami" {
      driver = "podman"

      volume_mount {
        volume      = "test-data"
        destination = "/data"
        read_only   = false
      }

      config {
        image      = "docker.io/library/alpine:latest"
        force_pull = true
        command    = "/bin/sh"
        args       = ["-c", "echo \"$(date) written by whoami\" >> /data/whoami.log && sleep infinity"]
        ports      = ["http"]
      }

      resources {
        memory = 21
      }
    }
  }
}
