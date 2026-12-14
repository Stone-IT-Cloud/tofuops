variable "lambda_memory_size" {
  type        = number
  default     = 512
  description = "Memory of the API lambda."
}

variable "sentry_dsn" {
  type        = string
  sensitive   = true
  description = "Sentry DSN."
}

variable "db_password" {
  type      = string
  sensitive = true
  default   = "not-a-real-secret"
}
