terraform {
  encryption {
    state {
      method = "aws_kms"
    }
  }
}
