terraform {
  required_version = ">= 1.15.8"

  backend "s3" {
    bucket               = "linia-tfstate-123456789012"
    key                  = "terraform.tfstate"
    region               = "us-east-1"
    workspace_key_prefix = "linia"
    use_lockfile         = true
    encrypt              = true
  }
}

terraform {
  encryption {
    state {
      method = "aws_kms"
    }
    plan {
      method = "aws_kms"
    }
  }
}

resource "aws_s3_bucket" "site" {
  count  = 2
  bucket = "linia-site"
}

resource "aws_lambda_function" "api" {
  for_each      = toset(["a", "b"])
  function_name = "linia-api"
}

resource "terraform_data" "marker" {
  input = "x"
}
