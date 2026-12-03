job "whoami" {
  datacenters = ["dc2"]
  namespace   = "default"
  type        = "service"

  group "whoami" {
    count = 2

    network {
      port "http" {
        to = 80
      }
    }

    service {
      name     = "whoami"
      port     = "http"
      provider = "nomad"
      tags     = [
        "traefik.http.routers.whoami-http.rule=Host(`whoami.max.lan`)",
        "traefik.http.routers.whoami-http.entrypoints=websecure",
        "traefik.http.routers.whoami-https.rule=Host(`whoami.mlg.si`)",
        "traefik.http.routers.whoami-https.entrypoints=websecure",
        "traefik.http.routers.whoami-https.middlewares=oauth-mlg-si",
      ]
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
