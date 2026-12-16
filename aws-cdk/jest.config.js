module.exports = {
  testEnvironment: 'node',
  roots: ['<rootDir>/test'],
  testMatch: ['**/*.test.ts'],
  // ワーカー 1 つが ts-jest と CDK の合成で約 4GB を使う。並列数を増やしても、実行時間は最も重い
  // テストファイルで決まるため短くならない。コア数に応じた既定値だと数十 GB を使うので 2 に抑える。
  maxWorkers: 2,
  // CDK の合成出力が OS の一時ディレクトリへ残らないよう、実行ごとの一時ディレクトリへ隔離する。
  globalSetup: '<rootDir>/test/support/jest-global-setup.cjs',
  globalTeardown: '<rootDir>/test/support/jest-global-teardown.cjs',
  transform: {
    '^.+\\.tsx?$': 'ts-jest'
  }
};
