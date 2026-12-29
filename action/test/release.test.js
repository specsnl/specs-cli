import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { describe, test } from 'node:test';

import { assetName, latestTag, requestedTag, verifyChecksum } from '../src/release.js';

describe('requestedTag', () => {
    for (const [name, version, actionRef, expected] of [
        ['takes the version input', 'v1.2.3', '', 'v1.2.3'],
        ['adds a missing v', '1.2.3', '', 'v1.2.3'],
        ['takes a prerelease', 'v1.2.3-rc.1', '', 'v1.2.3-rc.1'],
        ['prefers the input over the tag of the action', 'v1.2.3', 'v2.0.0', 'v1.2.3'],
        ['falls back to the tag of the action', '', 'v2.0.0', 'v2.0.0'],
        ['ignores a branch', '', 'main', undefined],
        ['ignores a commit SHA', '', 'ed1fcafb08e7292ff62d11f66a797d11c179001e', undefined],
        ['ignores a missing ref', '', '', undefined],
    ]) {
        test(name, () => assert.equal(requestedTag(version, actionRef), expected));
    }

    for (const version of ['latest', '1.2', '../v1.2.3', 'v1.2.3/../v1.0.0']) {
        test(`rejects ${version}`, () => {
            assert.throws(() => requestedTag(version, 'v2.0.0'), /is not a version/);
        });
    }
});

describe('assetName', () => {
    for (const [platform, arch, expected] of [
        ['linux', 'x64', 'specs_linux_amd64.tar.gz'],
        ['linux', 'arm64', 'specs_linux_arm64.tar.gz'],
        ['darwin', 'x64', 'specs_darwin_amd64.tar.gz'],
        ['darwin', 'arm64', 'specs_darwin_arm64.tar.gz'],
    ]) {
        test(`${platform} ${arch}`, () => assert.equal(assetName(platform, arch), expected));
    }

    test('rejects an OS without a release', () => {
        assert.throws(() => assetName('win32', 'x64'), /no specs release for win32 x64/);
    });

    test('rejects an architecture without a release', () => {
        assert.throws(() => assetName('linux', 'arm'), /no specs release for linux arm/);
    });
});

describe('latestTag', () => {
    const answering = (statusCode, headers) => ({ head: async () => ({ message: { statusCode, headers } }) });

    test('reads the tag from the redirect', async () => {
        const location = 'https://github.com/specsnl/specs-cli/releases/tag/v1.2.3';
        assert.equal(await latestTag(answering(302, { location })), 'v1.2.3');
    });

    test('fails without a redirect to a release', async () => {
        await assert.rejects(latestTag(answering(503, {})), /answered 503/);
        await assert.rejects(
            latestTag(answering(302, { location: 'https://github.com/specsnl/specs-cli/releases' })),
            /answered 302/,
        );
    });
});

describe('verifyChecksum', () => {
    const asset = 'specs_linux_amd64.tar.gz';
    const content = Buffer.from('archive');
    const sum = createHash('sha256').update(content).digest('hex');

    test('accepts a matching checksum', () => {
        verifyChecksum(asset, content, `${'0'.repeat(64)}  specs_linux_arm64.tar.gz\n${sum}  ${asset}\n`);
    });

    test('rejects a different checksum', () => {
        assert.throws(
            () => verifyChecksum(asset, content, `${'0'.repeat(64)}  ${asset}\n`),
            /The checksum of specs_linux_amd64\.tar\.gz is/,
        );
    });

    test('rejects a missing checksum', () => {
        assert.throws(() => verifyChecksum(asset, content, `${sum}  other.tar.gz\n`), /has no checksum/);
    });
});
