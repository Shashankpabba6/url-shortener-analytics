-- runs once when the postgres volume is first created: a separate database for the test suite,
-- because the integration tests drop and recreate tables
CREATE DATABASE short_test OWNER short;
