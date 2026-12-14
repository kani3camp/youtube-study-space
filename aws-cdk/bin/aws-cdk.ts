#!/usr/bin/env node
import 'source-map-support/register';
import * as cdk from 'aws-cdk-lib';
import { AwsCdkStack } from '../lib/aws-cdk-stack';
import { requireNonEmptyStringParameters } from '../lib/required-parameter-guard';
import { loadGitHubDeployTargets } from '../lib/github-deploy-targets';
import {
  GitHubOidcDeployStack,
  bootstrapQualifierOf,
} from '../lib/github-oidc-deploy-stack';

const app = new cdk.App();
const stack = new AwsCdkStack(app, 'AwsCdkStack', {
  /* If you don't specify 'env', this stack will be environment-agnostic.
   * Account/Region-dependent features and context lookups will not work,
   * but a single synthesized template can be deployed anywhere. */

  /* Uncomment the next line to specialize this stack for the AWS Account
   * and Region that are implied by the current CLI configuration. */
  // env: { account: process.env.CDK_DEFAULT_ACCOUNT, region: process.env.CDK_DEFAULT_REGION },

  /* Uncomment the next line if you know exactly what Account and Region you
   * want to deploy the stack to. */
  // env: { account: '123456789012', region: 'us-east-1' },

  /* For more information, see https://docs.aws.amazon.com/cdk/latest/guide/environments.html */
});

requireNonEmptyStringParameters(stack, [
  'GoogleCloudProject',
  'GcpWifAudience',
  'GcpWifServiceAccountEmail',
]);

// GitHub Actions から AwsCdkStack をデプロイするための OIDC 信頼（管理者が一度だけ適用する）。
// ワークフローは `--exclusively` で AwsCdkStack だけをデプロイし、これらのスタックには触れない。
const deployTargets = loadGitHubDeployTargets();
for (const target of Object.values(deployTargets.targets)) {
  new GitHubOidcDeployStack(app, target.trustStackName, {
    config: deployTargets,
    target,
    bootstrapQualifier: bootstrapQualifierOf(app),
  });
}
