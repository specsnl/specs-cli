import * as core from '@actions/core';

import { install } from './install.js';

install({
    version: core.getInput('version'),
    actionRef: process.env.GITHUB_ACTION_REF ?? '',
}).catch((error) => core.setFailed(error.message));
