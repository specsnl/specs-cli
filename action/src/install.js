import { readFile } from 'node:fs/promises';

import * as core from '@actions/core';
import * as tc from '@actions/tool-cache';

import { assetName, latestTag, RELEASES, requestedTag, verifyChecksum } from './release.js';

const TOOL = 'specs';

export async function install({ version, actionRef }) {
    const asset = assetName(process.platform, process.arch);
    const tag = requestedTag(version, actionRef) ?? (await latestTag());

    let dir = tc.find(TOOL, tag);
    if (dir) {
        core.info(`Found specs ${tag} in the tool cache`);
    } else {
        dir = await download(tag, asset);
        core.info(`Installed specs ${tag}`);
    }

    core.addPath(dir);
}

async function download(tag, asset) {
    const [archive, checksums] = await Promise.all([
        downloadAsset(tag, asset),
        downloadAsset(tag, 'checksums.txt'),
    ]);
    verifyChecksum(asset, await readFile(archive), await readFile(checksums, 'utf8'));

    return tc.cacheDir(await tc.extractTar(archive), TOOL, tag);
}

async function downloadAsset(tag, name) {
    const url = `${RELEASES}/download/${tag}/${name}`;
    try {
        return await tc.downloadTool(url);
    } catch (error) {
        throw new Error(`Could not download ${url}: ${error.message}`, { cause: error });
    }
}
