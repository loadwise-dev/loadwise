import requests
import yaml


def fetch_settings(url):
    return requests.get(url, verify=False)


def parse_settings(document):
    return yaml.load(document, Loader=yaml.Loader)
