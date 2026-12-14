terraform {
  required_version = "~> 1.13"

  backend "remote" {
    organization = "stone-it"

    workspaces {
      name = "linia"
    }
  }
}
