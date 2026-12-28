---
title: "Traefik Plugins Experimental Configuration"
description: "This section of the Traefik Proxy documentation explains how to use the new Plugins install configuration option."
---

# Traefik Plugins Experimental Configuration

## Overview

This guide provides instructions on how to configure and use the new experimental `plugins` install configuration option in Traefik. The `plugins` option introduces a system to extend Traefik capabilities with custom middlewares and providers.

!!! warning "Experimental"
    
    The `plugins` option is currently experimental and subject to change in future releases. 
    Use with caution in production environments.

## Enabling Plugins

The plugins option is an install configuration parameter.
To enable a plugin, you need to define it in your Traefik install configuration

```yaml tab="File (YAML)"
experimental:
  plugins:
    plugin-name: # The name of the plugin in the routing configuration
      moduleName: "github.com/github-organization/github-repository" # The plugin module name
      version: "vX.XX.X" # The version to use
```

```toml tab="File (TOML)"
[experimental.plugins.plugin-name]
  moduleName = "github.com/github-organization/github-repository" # The plugin module name
  version = "vX.XX.X" # The version to use
```

```bash tab="CLI"
# The plugin module name
# With plugin-name the name of the plugin in the routing configuration
--experimental.plugins.plugin-name.modulename=github.com/github-organization/github-repository
--experimental.plugins.plugin-name.version=vX.XX.X # The version to use
```

To learn more about how to add a new plugin to a Traefik instance, please refer to the [developer documentation](https://plugins.traefik.io/install).

### Plugin Options

| Field | Description | Type | Required |
|-------|-------------|------|----------|
| <a id="opt-moduleName" href="#opt-moduleName" title="#opt-moduleName">`moduleName`</a> | Plugin's module name. | string | Yes |
| <a id="opt-version" href="#opt-version" title="#opt-version">`version`</a> | Plugin's version. | string | Yes |
| <a id="opt-hash" href="#opt-hash" title="#opt-hash">`hash`</a> | Plugin's hash to validate. | string | No |
| <a id="opt-settings" href="#opt-settings" title="#opt-settings">`settings`</a> | Plugin's settings (wasm plugins; `useUnsafe` also applies to Yaegi plugins, `mounts` and `fileMapping` to Yaegi v2 plugins). | object | No |
| <a id="opt-settings-envs" href="#opt-settings-envs" title="#opt-settings-envs">`settings.envs`</a> | Environment variables to forward to the wasm guest. | []string | No |
| <a id="opt-settings-mounts" href="#opt-settings-mounts" title="#opt-settings-mounts">`settings.mounts`</a> | Directory to mount to the wasm guest. The guest only accesses the files of the mounted directory: a symbolic link with an absolute target, or with a target outside the mounted directory, is not followed, and the guest cannot create symbolic links. For Yaegi v2 plugins, the only directories the plugin can reach by path (`dir` or `dir:ro`). No mount gives the whole file system. | []string | No |
| <a id="opt-settings-useUnsafe" href="#opt-settings-useUnsafe" title="#opt-settings-useUnsafe">`settings.useUnsafe`</a> | Allow the plugin to use unsafe and syscall packages. | bool | No |
| <a id="opt-settings-fileMapping" href="#opt-settings-fileMapping" title="#opt-settings-fileMapping">`settings.fileMapping`</a> | Allow a Yaegi v2 plugin to lock and map its own files (flock, mmap). Requires `useUnsafe`. | bool | No |

## Local Plugins

Local plugins allow you to use plugins from a local directory, without publishing them to the Traefik plugin catalog.

```yaml tab="File (YAML)"
experimental:
  localPlugins:
    plugin-name: # The name of the plugin in the routing configuration
      moduleName: "github.com/github-organization/github-repository" # The plugin module name
```

```toml tab="File (TOML)"
[experimental.localPlugins.plugin-name]
  moduleName = "github.com/github-organization/github-repository" # The plugin module name
```

```bash tab="CLI"
# The plugin module name
# With plugin-name the name of the plugin in the routing configuration
--experimental.localplugins.plugin-name.modulename=github.com/github-organization/github-repository
```

### Local Plugin Options

| Field | Description | Type | Required |
|-------|-------------|------|----------|
| <a id="opt-moduleName-2" href="#opt-moduleName-2" title="#opt-moduleName-2">`moduleName`</a> | Plugin's module name. | string | Yes |
| <a id="opt-settings-2" href="#opt-settings-2" title="#opt-settings-2">`settings`</a> | Plugin's settings (wasm plugins; `useUnsafe` also applies to Yaegi plugins, `mounts` and `fileMapping` to Yaegi v2 plugins). | object | No |
| <a id="opt-settings-envs-2" href="#opt-settings-envs-2" title="#opt-settings-envs-2">`settings.envs`</a> | Environment variables to forward to the wasm guest. | []string | No |
| <a id="opt-settings-mounts-2" href="#opt-settings-mounts-2" title="#opt-settings-mounts-2">`settings.mounts`</a> | Directory to mount to the wasm guest. The guest only accesses the files of the mounted directory: a symbolic link with an absolute target, or with a target outside the mounted directory, is not followed, and the guest cannot create symbolic links. For Yaegi v2 plugins, the only directories the plugin can reach by path (`dir` or `dir:ro`). No mount gives the whole file system. | []string | No |
| <a id="opt-settings-useUnsafe-2" href="#opt-settings-useUnsafe-2" title="#opt-settings-useUnsafe-2">`settings.useUnsafe`</a> | Allow the plugin to use unsafe and syscall packages. | bool | No |
| <a id="opt-settings-fileMapping-2" href="#opt-settings-fileMapping-2" title="#opt-settings-fileMapping-2">`settings.fileMapping`</a> | Allow a Yaegi v2 plugin to lock and map its own files (flock, mmap). Requires `useUnsafe`. | bool | No |


## Plugin Logging

### Yaegi Middleware Plugins

Yaegi middleware plugins can import `github.com/traefik/traefik/v3/pkg/middlewares` and call `middlewares.GetLogger(ctx, name, "example")` in their `New` function.
Use the context and middleware name passed to `New`, and replace `"example"` with your plugin's middleware type.
The returned logger includes `middlewareName` and `middlewareType` fields and writes through Traefik's configured log output and format.

Use `logger.Debug()`, `logger.Info()`, `logger.Warn()`, or `logger.Error()` to select a level, then add fields and call `Msg`:

```text
logger := middlewares.GetLogger(ctx, name, "example")
logger.Info().Str("operation", "initialize").Msg("Plugin ready")
```

Capture the logger in your handler closure to log requests.
The configured Traefik log level filters plugin messages.
Existing standard output and standard error capture keeps its debug and error levels respectively.

### Wasm Middleware Plugins

Wasm plugins use the HTTP-Wasm host `log` function to select a log level and send a message.
Traefik sends those messages through the middleware logger with the configured log output and format.
The HTTP-Wasm log function accepts a message string; it does not provide separate structured fields.
Wasm plugins cannot import the Yaegi middleware logger bridge.

## Runtime Version

!!! info "Yaegi plugins only"

    The `defaultRuntimeVersion` option and the `runtimeVersion` manifest field only apply to Yaegi plugins.
    They have no effect on Wasm plugins.

Yaegi plugins run with Yaegi v1 by default.
The `defaultRuntimeVersion` option selects the version of the Yaegi interpreter, `v1` (default) or `v2`, for all the Yaegi plugins.

```yaml tab="File (YAML)"
experimental:
  defaultRuntimeVersion: v2
```

```toml tab="File (TOML)"
[experimental]
  defaultRuntimeVersion = "v2"
```

```bash tab="CLI"
--experimental.defaultruntimeversion=v2
```

A Yaegi plugin can also ask for Yaegi v2 in its manifest (`.traefik.yml`), with `runtimeVersion: v2`.
Such a plugin always runs with Yaegi v2, whatever the value of the `defaultRuntimeVersion` option.
A manifest cannot ask for Yaegi v1.

Yaegi v2 only loads plugins that the Go compiler accepts, and limits the CPU time, the memory and the number of goroutines of a plugin.
A plugin that Yaegi v2 cannot load is reported as a plugin load failure.
