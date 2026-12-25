\set app_password `cat /run/secrets/app-password`
CREATE ROLE alertforge LOGIN PASSWORD :'app_password';
CREATE DATABASE alertforge OWNER alertforge;
