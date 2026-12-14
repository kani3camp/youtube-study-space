#!/usr/bin/env node
import 'source-map-support/register';
import * as cdk from 'aws-cdk-lib';
import { configureApp } from '../lib/app';

// スタックの構成は lib/app.ts（GitHub OIDC 信頼スタックは `-c githubOidcTrust=true` のときだけ）。
const productionMode =
	process.env.CDK_GITHUB_PRODUCTION_MODE === 'diff'
		? 'diff'
		: process.env.CDK_GITHUB_PRODUCTION_MODE === 'deploy' || process.env.CDK_GITHUB_PRODUCTION === 'true'
			? 'deploy'
			: false
configureApp(new cdk.App(), productionMode)
