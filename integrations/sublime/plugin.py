import json

import sublime
from LSP.plugin import AbstractPlugin, register_plugin, unregister_plugin


class LoadwisePlugin(AbstractPlugin):
    @classmethod
    def name(cls):
        return "loadwise"

    @classmethod
    def additional_variables(cls):
        try:
            runtime = json.loads(sublime.load_resource("Packages/LSP-loadwise/runtime.json"))
            if isinstance(runtime, dict) and all(
                isinstance(runtime.get(key), str) and runtime[key].strip()
                for key in ("loadwise_node", "loadwise_cli")
            ):
                return runtime
        except (OSError, ValueError):
            pass
        raise RuntimeError(
            "Loadwise runtime.json is missing or invalid. Run npx loadwise editor setup --editor sublime again."
        )


def plugin_loaded():
    register_plugin(LoadwisePlugin)


def plugin_unloaded():
    unregister_plugin(LoadwisePlugin)
