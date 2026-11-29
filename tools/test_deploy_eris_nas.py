import copy
from contextlib import closing, redirect_stdout
import io
import json
from pathlib import Path, PurePosixPath
import sqlite3
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import MagicMock, patch

from deploy_eris_nas import backup_database, check_delegation_beneficiary, main, prepare, web_service


class DeployErisNASTest(unittest.TestCase):
    def test_private_pair_preflight_uses_host_connection_and_only_reads(self):
        revision = 'a' * 40
        image = 'ghcr.io/hloiseau/le-concierge@sha256:' + 'b' * 64
        config = {'services': {'api': {'image': image}, 'bot': {'image': image}}}
        inspected = {'Config': {'Labels': {'org.opencontainers.image.revision': revision}, 'Image': image,
                                'Env': ['ERIS_PROTOCOL=responses', 'ERIS_PROFILE=v2', 'ERIS_MODEL=test']}}
        factory = MagicMock()
        middleware = factory.return_value.__enter__.return_value
        middleware.call.return_value = config
        out = io.StringIO()
        with tempfile.TemporaryDirectory() as directory:
            arguments = ['deploy', '--root', directory, '--revision', revision, '--previous-revision', revision,
                         '--media-request-delegation', '11111:22222']
            with (patch.dict('sys.modules', truenas_api_client=SimpleNamespace(Client=factory)),
                  patch('sys.argv', arguments), patch('deploy_eris_nas.inspect', return_value=inspected),
                  patch('deploy_eris_nas.database_status', return_value={'main_schema': 9}),
                  patch('deploy_eris_nas.check_delegation_beneficiary') as check, redirect_stdout(out)):
                main()
            check.assert_called_once_with(Path(directory).resolve(), '11111:22222')
        factory.assert_called_once_with(uri='ws+unix:///var/run/middleware/middlewared-internal.sock')
        middleware.call.assert_called_once_with('app.config', 'media-hub')
        self.assertEqual(json.loads(out.getvalue()), {'phase': 'preflight', 'previous_revision': revision,
                         'target_revision': revision, 'main_schema': 9, 'media_request_beneficiary_linked': True})
        self.assertNotIn('environment', config['services']['api'])

    def test_media_delegation_changes_only_the_explicit_api_setting(self):
        image = 'ghcr.io/hloiseau/le-concierge@sha256:' + 'a' * 64
        config = {'services': {'api': {'image': image, 'environment': {'ADMIN_DISCORD_IDS': '33333'}},
                               'bot': {'image': image}, 'hub': {'image': 'keep'}}}
        expected = copy.deepcopy(config)
        expected['services']['api']['environment']['ERIS_MEDIA_REQUEST_DELEGATION'] = '11111:22222'
        for before in (config, expected):
            self.assertEqual(prepare(before, image, media_request_delegation='11111:22222'), expected)
        for other in ('11111:33333', '11111:11111', '*:22222', 'invalid'):
            with self.assertRaises(ValueError):
                prepare(expected, image, media_request_delegation=other)
        self.assertNotIn('ERIS_MEDIA_REQUEST_DELEGATION', config['services']['api']['environment'])
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            with closing(sqlite3.connect(root / 'concierge.db')) as db:
                db.execute('CREATE TABLE users(discord_id TEXT, plex_id TEXT)')
                db.execute("INSERT INTO users VALUES('22222', '22')")
                db.commit()
            check_delegation_beneficiary(root, '11111:22222')
            with self.assertRaises(ValueError):
                check_delegation_beneficiary(root, '22222:11111')

    def test_only_api_and_bot_images_change(self):
        config = {'services': {name: {'image': 'previous-' + name, 'environment': {'PRIVATE': 'keep'}, 'volumes': ['keep']} for name in ('api', 'bot', 'hub', 'eris', 'eris-auth')}, 'networks': {'keep': {}}}
        original = copy.deepcopy(config)
        pinned = 'ghcr.io/hloiseau/le-concierge@sha256:' + 'a' * 64
        updated = prepare(config, pinned)
        self.assertEqual(config, original)
        for name in ('api', 'bot'):
            self.assertEqual(updated['services'][name]['image'], pinned)
            updated['services'][name]['image'] = config['services'][name]['image']
        self.assertEqual(updated, original)

    def test_mutable_or_unrelated_image_is_rejected(self):
        for image in ('ghcr.io/hloiseau/le-concierge:edge', 'ghcr.io/example/other@sha256:' + 'a' * 64):
            with self.assertRaises(ValueError):
                prepare({'services': {}}, image)

    def test_explicit_tools_preserve_other_services_and_private_configuration(self):
        config={'services':{name:{'image':'old-'+name,'environment':{'PRIVATE':'keep'},'volumes':['keep']} for name in ('api','bot','hub','eris','eris-auth')}}
        original=copy.deepcopy(config)
        web=web_service(PurePosixPath('/mnt/task'), 'synthetic-secret')
        updated=prepare(config,'ghcr.io/hloiseau/le-concierge@sha256:'+'a'*64,'ghcr.io/hloiseau/le-hub@sha256:'+'b'*64,web,'https://gifts.example')
        self.assertEqual(config,original)
        self.assertEqual(updated['services']['eris'],original['services']['eris'])
        self.assertEqual(updated['services']['eris-auth'],original['services']['eris-auth'])
        self.assertEqual(updated['services']['bot']['environment'],original['services']['bot']['environment'])
        self.assertEqual(updated['services']['api']['environment']['PRIVATE'],'keep')
        self.assertEqual(updated['services']['api']['environment']['OUICHEUR_URL'],'https://gifts.example')
        self.assertEqual(updated['services']['api']['environment']['ERIS_WEB_URL'],'http://searxng:8080')
        service=updated['services']['searxng']
        self.assertTrue(service['read_only'])
        self.assertNotIn('ports',service)
        self.assertEqual(service['environment']['SEARXNG_SECRET'],'synthetic-secret')
        self.assertEqual(service['volumes'],['/mnt/task/eris-web/settings.yml:/etc/searxng/settings.yml:ro'])
        with self.assertRaises(ValueError):prepare(updated,'ghcr.io/hloiseau/le-concierge@sha256:'+'a'*64,web=web)
        with self.assertRaises(ValueError):prepare(config,'ghcr.io/hloiseau/le-concierge@sha256:'+'a'*64,hub_image='ghcr.io/hloiseau/le-hub:edge')
        for origin in ['http://gifts.example','https://user:secret@gifts.example','https://gifts.example/path','https://gifts.example?q=x']:
            with self.assertRaises(ValueError):prepare(config,'ghcr.io/hloiseau/le-concierge@sha256:'+'a'*64,ouicheur_origin=origin)

    def test_sqlite_backup_includes_committed_wal_and_refuses_overwrite(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory).resolve() / 'source.db'
            destination = source.with_name('backup.db')
            with closing(sqlite3.connect(source)) as db:
                db.execute('PRAGMA journal_mode=WAL')
                db.execute('CREATE TABLE sample(value TEXT)')
                db.execute("INSERT INTO sample VALUES('synthetic')")
                db.commit()
                backup_database(source, destination)
                with closing(sqlite3.connect(destination)) as copied:
                    self.assertEqual(copied.execute('SELECT value FROM sample').fetchone()[0], 'synthetic')
                with self.assertRaises(FileExistsError):
                    backup_database(source, destination)


if __name__ == '__main__':
    unittest.main()
