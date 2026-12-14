terraform {
  required_version = ">= 1.1, < 2.0"

  backend "s3" {
    bucket = "migrated-tfstate-123456789012"
    key    = "terraform.tfstate"
    region = "us-east-1"
  }
}
