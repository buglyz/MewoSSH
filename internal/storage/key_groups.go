package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"mewossh/internal/core"

	"github.com/egoist/mygo/plugins/sqlite"
)

func (s *Store) ListSSHKeyGroups(ctx context.Context) ([]core.SSHKeyGroup, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name FROM ssh_key_groups ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	groups := make([]core.SSHKeyGroup, 0, len(rows.Values))
	for _, row := range rows.Values {
		groups = append(groups, core.SSHKeyGroup{ID: asString(row[0]), Name: asString(row[1])})
	}
	return groups, nil
}

func (s *Store) SaveSSHKeyGroup(ctx context.Context, group core.SSHKeyGroup) (core.SSHKeyGroup, error) {
	group, stmt, err := keyGroupStatement(group)
	if err != nil {
		return group, err
	}
	_, err = s.db.Execute(ctx, stmt.SQL, stmt.Args...)
	return group, err
}

func keyGroupStatement(group core.SSHKeyGroup) (core.SSHKeyGroup, sqlite.Statement, error) {
	group.Name = strings.TrimSpace(group.Name)
	if group.Name == "" {
		return group, sqlite.Statement{}, errors.New("请输入分组名称")
	}
	if group.ID == "" {
		group.ID = NewID("keygrp")
	}
	return group, sqlite.Statement{
		SQL:  `INSERT INTO ssh_key_groups (id, name) VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET name=excluded.name`,
		Args: []any{group.ID, group.Name},
	}, nil
}

// DeleteSSHKeyGroup leaves its keys, vault secrets and host references intact.
func (s *Store) DeleteSSHKeyGroup(ctx context.Context, id string) error {
	_, err := s.db.Execute(ctx, `DELETE FROM ssh_key_groups WHERE id=?`, id)
	return err
}

func (s *Store) MoveSSHKey(ctx context.Context, keyID, groupID string) error {
	res, err := s.db.Execute(ctx, `UPDATE ssh_keys SET group_id=NULLIF(?, ''), updated_at=? WHERE id=? AND deleted_at=0`, groupID, time.Now().UnixMilli(), keyID)
	if err == nil && res.Changes == 0 {
		return errors.New("密钥已移除")
	}
	return err
}
