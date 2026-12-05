#!/usr/bin/env python3
"""Export a credential-free Typecho 1.3.0 snapshot through a local Unix socket.

Run on the source host as its database operator. Output contains private drafts
and moderation history and belongs in a restricted backup directory.
"""
import argparse
import hashlib
import json
from pathlib import Path
import re
import sys
import time

import pymysql


def table_prefix(value):
    if re.fullmatch(r"[A-Za-z0-9_]*", value) is None:
        raise argparse.ArgumentTypeError("table prefix must contain only letters, digits, or underscores")
    return value


def parse_args():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, required=True,
                        help='Typecho installation root, for example /var/www/blog.example.com')
    parser.add_argument('--database', required=True,
                        help='MariaDB database name of the Typecho site')
    parser.add_argument('--prefix', type=table_prefix, default='typecho_',
                        help='Typecho table prefix (default: %(default)s)')
    parser.add_argument('--socket', default='/run/mysqld/mysqld.sock',
                        help='local MariaDB Unix socket (default: %(default)s)')
    parser.add_argument('--source-url', required=True,
                        help='stable public URL of the source site; reuse the same value on every rerun')
    return parser.parse_args()


def php_value(raw):
    data = raw.encode('utf-8')
    pos = 0

    def parse(depth=0):
        nonlocal pos
        if depth > 12 or pos >= len(data):
            raise ValueError('invalid attachment metadata')
        kind = chr(data[pos])
        pos += 1
        if kind == 'N':
            if data[pos:pos + 1] != b';':
                raise ValueError('invalid null')
            pos += 1
            return None
        if data[pos:pos + 1] != b':':
            raise ValueError('invalid separator')
        pos += 1
        end = data.find(b':' if kind in ('s', 'a') else b';', pos)
        if end < 0:
            raise ValueError('invalid length')
        number = int(data[pos:end])
        pos = end + 1
        if kind in ('i', 'b'):
            return bool(number) if kind == 'b' else number
        if number < 0 or number > 100000:
            raise ValueError('metadata exceeds limit')
        if kind == 's':
            if data[pos:pos + 1] != b'"':
                raise ValueError('invalid string')
            pos += 1
            value = data[pos:pos + number].decode('utf-8')
            pos += number
            if data[pos:pos + 2] != b'";':
                raise ValueError('invalid string end')
            pos += 2
            return value
        if kind == 'a':
            if data[pos:pos + 1] != b'{':
                raise ValueError('invalid array')
            pos += 1
            result = {}
            for _ in range(number):
                key = parse(depth + 1)
                result[str(key)] = parse(depth + 1)
            if data[pos:pos + 1] != b'}':
                raise ValueError('invalid array end')
            pos += 1
            return result
        raise ValueError('unsupported serialized type')

    result = parse()
    if pos != len(data):
        raise ValueError('trailing attachment metadata')
    return result


def main():
    args = parse_args()
    root = args.root.resolve()
    connection = pymysql.connect(
        unix_socket=args.socket,
        user='root',
        database=args.database,
        charset='utf8mb4',
        cursorclass=pymysql.cursors.DictCursor,
    )
    snapshot = {
        'format': 'hoshiki.typecho/v1',
        'source': args.source_url,
        'captured_at': int(time.time()),
        'typecho_version': '1.3.0',
    }
    try:
        with connection.cursor() as cursor:
            cursor.execute('FLUSH TABLES WITH READ LOCK')
            try:
                selections = {
                    'contents': ('cid,title,slug,created,modified,text,`order`,authorId,'
                                 'template,type,status,parent,allowComment,allowFeed'),
                    'comments': 'coid,cid,created,author,authorId,ownerId,text,type,status,parent',
                    'metas': 'mid,name,slug,type,description,count,`order`,parent',
                    'relationships': 'cid,mid',
                    'users': 'uid,name,screenName',
                    'fields': 'cid,name,type,str_value,int_value,float_value',
                    'links': 'lid,name,url,sort,image,description,state,`order`',
                    'notices': ('id,title,content,type,visible,start_time,end_time,created,'
                                'modified,order_num,default_lang,i18n'),
                }
                for name, fields in selections.items():
                    table = 'notice' if name == 'notices' else name
                    cursor.execute('SELECT ' + fields + ' FROM ' + args.prefix + table)
                    snapshot[name] = cursor.fetchall()
                cursor.execute(
                    'SELECT name,value FROM ' + args.prefix + 'options WHERE name IN '
                    "('siteUrl','title','description','rewrite','theme','timezone','routingTable',"
                    "'commentsOrder','commentsPageSize','commentsRequireModeration')"
                )
                snapshot['options'] = {row['name']: row['value'] for row in cursor.fetchall()}
                cursor.execute(
                    'SELECT cid,CASE WHEN password IS NULL OR password="" THEN 0 ELSE 1 END '
                    'AS protected FROM ' + args.prefix + 'contents'
                )
                protected = {row['cid']: bool(row['protected']) for row in cursor.fetchall()}
                for content in snapshot['contents']:
                    content['protected'] = protected.get(content['cid'], False)
            finally:
                cursor.execute('UNLOCK TABLES')
    finally:
        connection.close()

    snapshot['attachments'] = []
    for row in snapshot['contents']:
        if row['type'] != 'attachment':
            continue
        if row['text'].lstrip().startswith('{'):
            meta = json.loads(row['text'])
        else:
            meta = php_value(row['text'])
        relative = str(meta.get('path', '')).lstrip('/')
        path = (root / relative).resolve()
        if not path.is_relative_to(root) or not path.is_file() or path.is_symlink():
            raise ValueError('attachment is missing or outside source root')
        with path.open('rb') as file:
            checksum = hashlib.file_digest(file, 'sha256').hexdigest()
        snapshot['attachments'].append({
            'cid': row['cid'],
            'path': relative,
            'name': str(meta.get('name', path.name)),
            'mime': str(meta.get('mime', meta.get('type', 'application/octet-stream'))),
            'size': path.stat().st_size,
            'sha256': checksum,
        })

    # Include ordinary upload files, including hand-inserted images.
    snapshot['files'] = []
    uploads = root / 'usr/uploads'
    if uploads.exists():
        for path in sorted(uploads.rglob('*')):
            if path.is_symlink():
                raise ValueError('symlink in uploads')
            if not path.is_file():
                continue
            with path.open('rb') as file:
                digest = hashlib.file_digest(file, 'sha256').hexdigest()
            snapshot['files'].append({
                'path': path.relative_to(root).as_posix(),
                'size': path.stat().st_size,
                'sha256': digest,
            })
    json.dump(snapshot, sys.stdout, ensure_ascii=False, separators=(',', ':'))


if __name__ == '__main__':
    main()
