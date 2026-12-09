---
title: Deprecations
description: Complete reference for UDS CLI deprecations, listing currently deprecated features and their scheduled removal versions.
---

This document tracks all currently deprecated features in UDS CLI. Deprecated features remain functional but are scheduled for removal in a future major release.

## Active deprecations

<!--
When adding a deprecation, include:
- Feature: What is being deprecated
- Deprecated In: The version where deprecation was announced (link to the PR)
- Details: Why it is being deprecated (Reason) and the recommended migration path (Migration)
- Removal Target: The projected major version for removal
-->

| Feature | Deprecated In | Details | Removal Target |
| ----------------------------------------------------------------------------------- | ----------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------- |
| Zarf package schema `zarf.dev/v1alpha1` | Unreleased    | **Reason.** Zarf deprecated the `v1alpha1` package schema. UDS CLI continues to support deployment of existing `v1alpha1` packages, including UDS Core packages, while migrations are underway. **Migration.** Follow the [Zarf migration guide](https://www.docs.zarf.dev/best-practices/v1alpha1-to-v1beta1/) to update package definitions to `zarf.dev/v1beta1`, then rebuild and verify the packages. | May 2027 (target). UDS CLI plans to end support in line with [Zarf's deprecation timeline](https://docs.zarf.dev/v1.0#v1alpha1-deprecation), once dependent packages, including UDS Core, have migrated to `zarf.dev/v1beta1`. |
