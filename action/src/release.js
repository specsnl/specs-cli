import { createHash } from 'node:crypto';

import { HttpClient } from '@actions/http-client';

export const RELEASES = 'https://github.com/specsnl/specs-cli/releases';

const RELEASE_TAG = /^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/;
const OS = { linux: 'linux', darwin: 'darwin' };
const ARCH = { x64: 'amd64', arm64: 'arm64' };

// Returns undefined when neither names a release: the caller then takes the latest.
export function requestedTag(version, actionRef) {
    if (version) {
        const tag = `v${version.replace(/^v/, '')}`;
        if (!RELEASE_TAG.test(tag)) {
            throw new Error(`'${version}' is not a version such as v1.2.3`);
        }
        return tag;
    }

    return RELEASE_TAG.test(actionRef) ? actionRef : undefined;
}

export function assetName(platform, arch) {
    if (!OS[platform] || !ARCH[arch]) {
        throw new Error(`There is no specs release for ${platform} ${arch}`);
    }

    return `specs_${OS[platform]}_${ARCH[arch]}.tar.gz`;
}

// Reads the tag from where /releases/latest redirects to. The API would need a
// token to stay clear of its rate limit.
export async function latestTag(
    client = new HttpClient('specs-cli-action', [], {
        allowRedirects: false,
        allowRetries: true,
        maxRetries: 3,
    }),
) {
    const { message } = await client.head(`${RELEASES}/latest`);
    const tag = message.headers.location?.split('/').pop();
    if (!RELEASE_TAG.test(tag ?? '')) {
        throw new Error(`Could not find the latest release: ${RELEASES}/latest answered ${message.statusCode}`);
    }

    return tag;
}

export function verifyChecksum(asset, content, checksums) {
    const expected = checksums
        .split('\n')
        .map((line) => line.trim().split(/\s+/))
        .find(([, name]) => name === asset)?.[0];
    if (!expected) {
        throw new Error(`checksums.txt has no checksum for ${asset}`);
    }

    const actual = createHash('sha256').update(content).digest('hex');
    if (actual !== expected) {
        throw new Error(`The checksum of ${asset} is ${actual}, but checksums.txt says ${expected}`);
    }
}
