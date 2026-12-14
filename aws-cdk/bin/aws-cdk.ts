#!/usr/bin/env node
import 'source-map-support/register';
import * as cdk from 'aws-cdk-lib';
import { configureApp } from '../lib/app';

// スタックの構成は lib/app.ts（GitHub OIDC 信頼スタックは `-c githubOidcTrust=true` のときだけ）。
configureApp(new cdk.App(), process.env.CDK_GITHUB_PRODUCTION === 'true');
