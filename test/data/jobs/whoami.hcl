job "whoami" {
  datacenters = ["dc2"]
  namespace   = "default"
  type        = "service"

  group "whoami" {
    count = 1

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

      config {
        image      = "docker.io/traefik/whoami"
        force_pull = true
        ports      = ["http"]
      }

      resources {
        memory = 20
      }
    }
  }
}
