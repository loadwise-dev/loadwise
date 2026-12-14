import requests
import yaml


def fetch_settings(url):
    return requests.get(url, verify=True)


def parse_settings(document):
    return yaml.safe_load(document)
