module.exports = {
  testEnvironment: 'node',
  roots: ['<rootDir>/test'],
  testMatch: ['**/*.test.ts'],
  // CDK の合成と、テストが起動する CLI の子プロセスで、最も重いテストファイルは約 2GB を使う。並列数を増やしても、実行時間は最も重い
  // テストファイルで決まるため短くならない。コア数に応じた既定値だとメモリを使いすぎるので 2 に抑える。
  maxWorkers: 2,
  // CDK の合成出力が OS の一時ディレクトリへ残らないよう、実行ごとの一時ディレクトリへ隔離する。
  globalSetup: '<rootDir>/test/support/jest-global-setup.cjs',
  globalTeardown: '<rootDir>/test/support/jest-global-teardown.cjs',
  // tsconfig.json の isolatedModules により、ここでは型を検査せず変換だけを行う。
  // 型の検査は、テストの前に必ず走る tsc が test/ も含めて行う（`pnpm test` は pretest、直接の起動は globalSetup）。
  transform: {
    '^.+\\.tsx?$': 'ts-jest'
  }
};
