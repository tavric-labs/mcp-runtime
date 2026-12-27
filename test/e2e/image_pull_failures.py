#!/usr/bin/env python3
"""Find pods whose image pull cannot recover without operator action.

Reads `kubectl get pods -A -o json` (and optionally the matching `Failed`
events) and reports containers waiting in ErrImagePull/ImagePullBackOff whose
registry error is a rate limit, an authorization refusal or a missing image.
Network errors, timeouts and 5xx responses are never reported: they recover.

With --state the script counts consecutive polls per pod, container and image,
drops entries that stopped failing, and prints only the failures that reached
--polls. Output is one tab-separated line per failure:
namespace/pod, container, image, error class, registry message.
"""
import argparse
import json
import re
import sys

PULL_REASONS = {'ErrImagePull', 'ImagePullBackOff'}

# Order matters: a rate-limited response can also carry the word "denied".
CLASSES = (
    ('429 Too Many Requests (registry rate limit)',
     re.compile(r'\b429\b|too many requests|toomanyrequests', re.I)),
    ('registry refused access (401/403)',
     re.compile(r'\b401\b|\b403\b|unauthorized|forbidden|access denied|denied:|insufficient_scope'
                r'|authorization failed|no basic auth credentials', re.I)),
    ('image or manifest not found',
     re.compile(r'manifest unknown|manifest_unknown|name unknown|name_unknown|: not found\b'
                r'|\b404 not found|repository does not exist', re.I)),
)


def classify(message):
    for label, pattern in CLASSES:
        if pattern.search(message or ''):
            return label
    return None


def event_messages(events):
    """Latest `Failed to pull image` message per (namespace, pod, image)."""
    latest = {}
    for item in (events or {}).get('items') or []:
        involved = item.get('involvedObject') or {}
        message = item.get('message') or ''
        match = re.match(r'Failed to pull image "([^"]+)"', message)
        if involved.get('kind') != 'Pod' or not match:
            continue
        key = (involved.get('namespace'), involved.get('name'), match.group(1))
        stamp = item.get('lastTimestamp') or item.get('eventTime') or ''
        if key not in latest or stamp >= latest[key][0]:
            latest[key] = (stamp, message)
    return {key: value[1] for key, value in latest.items()}


def scan(pods, events=None):
    by_event = event_messages(events)
    found = []
    for pod in (pods or {}).get('items') or []:
        meta = pod.get('metadata') or {}
        status = pod.get('status') or {}
        statuses = (status.get('initContainerStatuses') or []) + (status.get('containerStatuses') or [])
        for container in statuses:
            waiting = (container.get('state') or {}).get('waiting') or {}
            if waiting.get('reason') not in PULL_REASONS:
                continue
            image = container.get('image') or ''
            message = waiting.get('message') or ''
            label = classify(message)
            if label is None:
                # Older kubelets report only "Back-off pulling image"; the
                # registry error is then on the pod's Failed event.
                message = by_event.get((meta.get('namespace'), meta.get('name'), image), '')
                label = classify(message)
            if label is None:
                continue
            found.append((
                '%s/%s' % (meta.get('namespace'), meta.get('name')),
                container.get('name') or '',
                image,
                label,
                ' '.join(message.split()),
            ))
    return found


def load(path):
    if not path:
        return None
    with open(path, encoding='utf-8') as handle:
        text = handle.read()
    return json.loads(text) if text.strip() else None


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--pods', required=True, help='kubectl get pods -A -o json output')
    parser.add_argument('--events', help='kubectl get events -A -o json output')
    parser.add_argument('--state', help='JSON file holding consecutive-poll counts')
    parser.add_argument('--polls', type=int, default=1, help='consecutive polls before reporting')
    args = parser.parse_args(argv)
    if args.polls < 1:
        parser.error('--polls must be at least 1')

    found = scan(load(args.pods), load(args.events))
    counts = {}
    if args.state:
        try:
            previous = load(args.state) or {}
        except (OSError, ValueError):
            previous = {}
        for row in found:
            key = '\t'.join(row[:4])
            counts[key] = int(previous.get(key, 0)) + 1
        with open(args.state, 'w', encoding='utf-8') as handle:
            json.dump(counts, handle)
    for row in found:
        if not args.state or counts['\t'.join(row[:4])] >= args.polls:
            print('\t'.join(row))
    return 0


if __name__ == '__main__':
    sys.exit(main())
