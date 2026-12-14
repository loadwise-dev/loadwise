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
        except (OSError, ValueError):
            return {}
        return runtime if isinstance(runtime, dict) else {}


def plugin_loaded():
    register_plugin(LoadwisePlugin)


def plugin_unloaded():
    unregister_plugin(LoadwisePlugin)
