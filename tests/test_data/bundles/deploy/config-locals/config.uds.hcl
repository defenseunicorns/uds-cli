locals {
  environment  = "edge"
  architecture = local.environment == "edge" ? "arm64" : "amd64"
}

options {
  architecture = local.architecture
}

variables = {
  image_tag = "${local.environment}-${local.architecture}"
}
