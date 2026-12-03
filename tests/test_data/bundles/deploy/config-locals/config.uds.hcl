# Copyright 2026 Defense Unicorns
# SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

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
